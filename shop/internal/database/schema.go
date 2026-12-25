package database

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

// How long Prepare waits between attempts. The pause doubles each time.
const (
	firstPause = 500 * time.Millisecond
	maxPause   = 15 * time.Second
)

// schemaTimeout is the most one attempt to apply the schema may take. No
// request waits for it, so it can be longer than the limit for a transaction.
const schemaTimeout = 5 * time.Second

// schemaLock is the number of the lock that pods take before they apply a
// schema. It means nothing; it only has to be the same in every pod.
const schemaLock = 7001

// Prepare applies schema, which must be safe to apply more than once. If that
// fails, such as because Postgres is down, it keeps trying until ctx is
// cancelled.
func (db *DB) Prepare(ctx context.Context, log *slog.Logger, schema string) {
	pause := firstPause
	for {
		err := db.apply(ctx, schema)
		if err == nil {
			db.ready.Store(true)
			log.Info("database ready")
			return
		}
		if ctx.Err() != nil {
			return
		}
		log.Warn("database not ready; will try again", "pause", pause.String(), "error", err)

		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return
		}
		pause = min(2*pause, maxPause)
	}
}

func (db *DB) apply(ctx context.Context, schema string) error {
	ctx, cancel := context.WithTimeout(ctx, schemaTimeout)
	defer cancel()

	// Use a connection of its own, without the pool's shorter limits.
	config := db.pool.Config().ConnConfig
	config.ConnectTimeout = schemaTimeout
	delete(config.RuntimeParams, "transaction_timeout")
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()

	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		// "CREATE TABLE IF NOT EXISTS" can still fail if two pods run it at the
		// same moment. This lock makes them take turns. Postgres lets go of it
		// when the transaction ends, even if the pod has gone.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", schemaLock); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
}

// Ready answers /readyz. It says no until the schema is applied, and yes from
// then on, even if Postgres goes down later. All pods use the same Postgres, so
// sending requests to another pod would not help. This way callers still reach
// us, and hear that it is the database that is down.
func (db *DB) Ready(w http.ResponseWriter, r *http.Request) {
	if !db.ready.Load() {
		http.Error(w, "the database schema is not applied yet", http.StatusServiceUnavailable)
		return
	}
	web.Health(w, r)
}
