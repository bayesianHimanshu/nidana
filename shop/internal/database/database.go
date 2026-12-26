// Package database lets one of the shop's services use its Postgres database,
// and says clearly what went wrong when that fails.
package database

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/call"
)

// maxConns is the most connections one pod opens. Our transactions take a few
// milliseconds, and orders for the same product wait for one row anyway, so
// more would not help. Postgres allows 100. Inventory and payments use 20
// between them even while an update briefly runs two pods of each.
const maxConns = 5

// DB is a service's database. Many requests can use it at once.
type DB struct {
	pool  *pgxpool.Pool
	limit time.Duration // the most a transaction may take, waiting included

	// slots has room for one value per connection. A transaction puts one in
	// before it asks the pool for a connection. The pool alone gives the same
	// "deadline exceeded" when all connections are busy and when Postgres
	// does not answer, and we want to tell those apart.
	slots chan struct{}

	ready   atomic.Bool // the schema is applied
	metrics *txMetrics
}

// FromEnv reads how to connect from the environment. It uses the same names as
// every Postgres program: PGHOST, PGPORT, PGUSER, PGPASSWORD and PGDATABASE.
func FromEnv() (*pgxpool.Config, error) {
	// Without these, pgx would try guesses such as your own user name.
	for _, name := range []string{"PGHOST", "PGUSER", "PGPASSWORD", "PGDATABASE"} {
		if os.Getenv(name) == "" {
			return nil, fmt.Errorf("%s must be set in the environment", name)
		}
	}
	// ParseConfig adds what is in the environment. Our Postgres has no TLS
	// certificate, so do not try TLS first on every connection.
	return pgxpool.ParseConfig("sslmode=disable")
}

// Open returns the database that config describes. It does not connect yet, so
// it works even if Postgres is down. No transaction may take longer than limit.
// It adds its metrics to reg.
func Open(config *pgxpool.Config, limit time.Duration, reg prometheus.Registerer) (*DB, error) {
	config = config.Copy()
	config.MaxConns = maxConns
	config.ConnConfig.ConnectTimeout = limit
	// Our own limit cannot help if this pod disappears in the middle of a
	// transaction. Postgres then ends it, so that it does not hold on to a row.
	config.ConnConfig.RuntimeParams["transaction_timeout"] = strconv.FormatInt(limit.Milliseconds(), 10)

	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		return nil, err
	}
	slots := make(chan struct{}, maxConns)
	return &DB{pool: pool, limit: limit, slots: slots, metrics: newTxMetrics(reg, slots)}, nil
}

// Close closes all connections, after the transactions that use them end.
func (db *DB) Close() { db.pool.Close() }

// Refused is the reason a transaction said no, such as "out of stock". The
// database did its job, so this is an answer and not a failure.
type Refused string

func (r Refused) Error() string { return string(r) }

// InTx runs do in a transaction. If do returns nil, the changes are kept;
// otherwise none of them are. It returns a Refused from do as it is, and
// anything else that goes wrong as an *Error.
func (db *DB) InTx(ctx context.Context, do func(context.Context, pgx.Tx) error) error {
	start := time.Now()
	err := db.inTx(ctx, do)
	db.metrics.count(err, time.Since(start))
	return err
}

func (db *DB) inTx(ctx context.Context, do func(context.Context, pgx.Tx) error) error {
	caller := ctx
	ctx, cancel := context.WithTimeout(caller, db.limit)
	defer cancel()

	// failed says what went wrong before the commit.
	failed := func(how How, err error) error {
		if caller.Err() != nil {
			how = CallerLeft
		}
		return &Error{How: how, Err: err}
	}

	select {
	case db.slots <- struct{}{}:
		defer func() { <-db.slots }()
	case <-ctx.Done():
		return failed(NoFreeConnection, ctx.Err())
	}
	conn, err := db.pool.Acquire(ctx)
	if err != nil {
		return failed(CannotConnect, err)
	}
	defer conn.Release()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return failed(howStatementFailed(ctx, err), err)
	}
	// After a commit this does nothing. If it fails, the connection is closed,
	// and Postgres then rolls back by itself.
	defer func() { _ = tx.Rollback(ctx) }()

	if err := do(ctx, tx); err != nil {
		var refused Refused
		if errors.As(err, &refused) {
			return refused
		}
		return failed(howStatementFailed(ctx, err), err)
	}
	// The last moment to stop without any doubt about the result.
	if err := ctx.Err(); err != nil {
		return failed(TooSlow, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return &Error{How: CommitUnclear, Err: err}
	}
	return nil
}

// How is the way the database failed. It goes in the log and the metrics.
type How string

// The ways the database can fail. After CommitUnclear, the changes may or may
// not have been kept. After all others, they certainly were not.
const (
	CannotConnect    How = "cannot connect"
	NoFreeConnection How = "no free connection in time"
	TooSlow          How = "statement or lock too slow"
	CommitUnclear    How = "commit unclear"
	Other            How = "other"

	// CallerLeft is not a fault: whoever called us hung up before the commit.
	CallerLeft How = "caller left"
)

// hows is every How, so that all of them are in the metrics from the start.
var hows = []How{CannotConnect, NoFreeConnection, TooSlow, CommitUnclear, Other, CallerLeft}

// howStatementFailed works out why a statement before the commit failed.
func howStatementFailed(ctx context.Context, err error) How {
	if ctx.Err() != nil {
		return TooSlow
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "25P04", // transaction_timeout
			"57014", // the statement was cancelled
			"55P03": // could not get a lock
			return TooSlow
		}
	}
	return Other
}

// Error is a failure of the database.
type Error struct {
	How How
	Err error
}

func (e *Error) Error() string { return fmt.Sprintf("database: %s: %v", e.How, e.Err) }

func (e *Error) Unwrap() error { return e.Err }

// Log logs the failure. log must already have the request ID.
func (e *Error) Log(log *slog.Logger) {
	level := slog.LevelError
	if e.How == CallerLeft {
		level = slog.LevelWarn
	}
	log.Log(context.Background(), level, "database failed", "how", string(e.How), "error", e.Err)
}

// Reply returns the status, code and message to give whoever called us.
func (e *Error) Reply() (status int, code, message string) {
	switch e.How {
	case CommitUnclear:
		return http.StatusInternalServerError, api.ServiceError, "the database failed; we do not know if the change was kept"
	case CallerLeft:
		return call.StatusClientGone, api.ClientGone, "the request was cancelled"
	default:
		return http.StatusServiceUnavailable, api.ServiceDown, "the database is not available; nothing was changed"
	}
}
