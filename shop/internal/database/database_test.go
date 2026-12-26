package database

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/database/dbtest"
)

// long is a limit that no test should reach.
const long = 30 * time.Second

const testSchema = `
CREATE TABLE IF NOT EXISTS things (id integer PRIMARY KEY);
INSERT INTO things VALUES (1) ON CONFLICT DO NOTHING;`

func open(t *testing.T, config *pgxpool.Config, limit time.Duration) *DB {
	t.Helper()
	db, err := Open(config, limit, prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// newDB returns an empty database with the test schema.
func newDB(t *testing.T, limit time.Duration) (*DB, *pgxpool.Config) {
	t.Helper()
	config := dbtest.New(t)
	db := open(t, config, limit)
	if err := db.apply(t.Context(), testSchema); err != nil {
		t.Fatal(err)
	}
	return db, config
}

func insert(id int) func(context.Context, pgx.Tx) error {
	return func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO things VALUES ($1)", id)
		return err
	}
}

func count(t *testing.T, config *pgxpool.Config) (n int) {
	t.Helper()
	if err := dbtest.Connect(t, config).QueryRow(t.Context(), "SELECT count(*) FROM things").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// wantCounted checks that db counted n transactions with this outcome.
func wantCounted(t *testing.T, db *DB, outcome string, n float64) {
	t.Helper()
	if got := testutil.ToFloat64(db.metrics.transactions.WithLabelValues(outcome)); got != n {
		t.Errorf("%v transactions counted as %q, want %v", got, outcome, n)
	}
}

// wantFailure checks how a transaction failed, how it was counted, and what
// callers are told.
func wantFailure(t *testing.T, db *DB, err error, how How, status int, code string) {
	t.Helper()
	var failed *Error
	if !errors.As(err, &failed) {
		t.Fatalf("got %v, want an *Error", err)
	}
	gotStatus, gotCode, _ := failed.Reply()
	if failed.How != how || gotStatus != status || gotCode != code {
		t.Errorf("got %q, %d %s; want %q, %d %s (%v)", failed.How, gotStatus, gotCode, how, status, code, err)
	}
	wantCounted(t, db, string(how), 1)
}

func TestInTxKeepsOrDropsAllChanges(t *testing.T) {
	db, config := newDB(t, long)
	if err := db.InTx(t.Context(), insert(2)); err != nil {
		t.Fatal(err)
	}
	const no = Refused("no")
	err := db.InTx(t.Context(), func(ctx context.Context, tx pgx.Tx) error {
		return errors.Join(insert(3)(ctx, tx), no)
	})
	var failed *Error
	if !errors.Is(err, no) || errors.As(err, &failed) {
		t.Errorf("got %v, want the Refused, and not as a failure", err)
	}
	if n := count(t, config); n != 2 {
		t.Errorf("%d things, want 2: one from the schema and one kept", n)
	}
	wantCounted(t, db, success, 1)
	wantCounted(t, db, refused, 1)
}

func TestCannotConnect(t *testing.T) {
	db := open(t, dbtest.Down(t, dbtest.Server(t)), long)
	err := db.InTx(t.Context(), insert(2))
	wantFailure(t, db, err, CannotConnect, http.StatusServiceUnavailable, api.ServiceDown)
}

func TestNoFreeConnection(t *testing.T) {
	reg := prometheus.NewRegistry()
	db, err := Open(dbtest.Server(t), time.Second, reg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Keep every connection busy. These hold on longer than the limit.
	var busy, done sync.WaitGroup
	letGo := make(chan struct{})
	busy.Add(maxConns)
	for range maxConns {
		done.Go(func() {
			_ = db.InTx(t.Context(), func(context.Context, pgx.Tx) error {
				busy.Done()
				<-letGo
				return Refused("test")
			})
		})
	}
	busy.Wait()
	const want = `
# HELP shop_db_connections_in_use Connections in use by a transaction, or being opened for one.
# TYPE shop_db_connections_in_use gauge
shop_db_connections_in_use 5
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(want), "shop_db_connections_in_use"); err != nil {
		t.Error(err)
	}

	err = db.InTx(t.Context(), insert(2)) // never gets as far as the insert
	close(letGo)
	done.Wait()
	wantFailure(t, db, err, NoFreeConnection, http.StatusServiceUnavailable, api.ServiceDown)
}

func TestMetricsBeforeTheFirstTransaction(t *testing.T) {
	reg := prometheus.NewRegistry()
	db, err := Open(dbtest.Server(t), long, reg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const want = `
# HELP shop_db_connections_in_use Connections in use by a transaction, or being opened for one.
# TYPE shop_db_connections_in_use gauge
shop_db_connections_in_use 0
# HELP shop_db_connections_limit The most connections this pod uses at once.
# TYPE shop_db_connections_limit gauge
shop_db_connections_limit 5
# HELP shop_db_transactions_total Database transactions.
# TYPE shop_db_transactions_total counter
shop_db_transactions_total{outcome="caller left"} 0
shop_db_transactions_total{outcome="cannot connect"} 0
shop_db_transactions_total{outcome="commit unclear"} 0
shop_db_transactions_total{outcome="no free connection in time"} 0
shop_db_transactions_total{outcome="other"} 0
shop_db_transactions_total{outcome="refused"} 0
shop_db_transactions_total{outcome="statement or lock too slow"} 0
shop_db_transactions_total{outcome="success"} 0
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(want)); err != nil {
		t.Error(err)
	}
}

func TestLockTooSlow(t *testing.T) {
	db, config := newDB(t, 300*time.Millisecond)
	other, err := dbtest.Connect(t, config).Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Until this transaction ends, nobody else can insert the same key.
	if err := insert(2)(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	wantFailure(t, db, db.InTx(t.Context(), insert(2)), TooSlow, http.StatusServiceUnavailable, api.ServiceDown)
}

// The connection is lost during the commit: a trigger that runs at that very
// moment makes Postgres drop it.
func TestCommitUnclear(t *testing.T) {
	db, config := newDB(t, long)
	dbtest.DropConnectionAtCommit(t, config, "things")
	err := db.InTx(t.Context(), insert(2))
	wantFailure(t, db, err, CommitUnclear, http.StatusInternalServerError, api.ServiceError)
}

func TestCallerLeft(t *testing.T) {
	db, config := newDB(t, long)
	ctx, cancel := context.WithCancel(t.Context())
	err := db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		defer cancel()
		return insert(2)(ctx, tx)
	})
	wantFailure(t, db, err, CallerLeft, 499, api.ClientGone)
	if n := count(t, config); n != 1 {
		t.Errorf("%d things, want 1: the change must not be kept", n)
	}
}

func TestOtherFailure(t *testing.T) {
	db, _ := newDB(t, long)
	err := db.InTx(t.Context(), insert(1)) // there is one already
	wantFailure(t, db, err, Other, http.StatusServiceUnavailable, api.ServiceDown)
}

// If a pod disappears in the middle of a transaction, only Postgres can end it.
func TestPostgresKnowsTheLimit(t *testing.T) {
	db, _ := newDB(t, 1500*time.Millisecond)
	var got string
	err := db.InTx(t.Context(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SHOW transaction_timeout").Scan(&got)
	})
	if err != nil || got != "1500ms" {
		t.Errorf("transaction_timeout = %q, %v; want 1500ms", got, err)
	}
}

func TestLogSaysHowItFailed(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil)).With("request_id", "R1")
	(&Error{How: TooSlow, Err: errors.New("x")}).Log(log)
	for _, want := range []string{`"level":"ERROR"`, `"request_id":"R1"`, `"how":"statement or lock too slow"`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("want %s in the log, got: %s", want, &logs)
		}
	}
}

func TestPodsThatStartTogether(t *testing.T) {
	config := dbtest.New(t)
	var wg sync.WaitGroup
	for range 10 {
		db := open(t, config, long)
		wg.Go(func() {
			if err := db.apply(t.Context(), testSchema); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := count(t, config); n != 1 {
		t.Errorf("%d things, want 1", n)
	}
}

func TestReady(t *testing.T) {
	ready := func(db *DB) int {
		w := httptest.NewRecorder()
		db.Ready(w, httptest.NewRequest("GET", "/readyz", nil))
		return w.Code
	}
	db := open(t, dbtest.New(t), long)
	if got := ready(db); got != http.StatusServiceUnavailable {
		t.Errorf("before the schema is applied: %d, want 503", got)
	}
	db.Prepare(t.Context(), slog.New(slog.DiscardHandler), testSchema)
	if got := ready(db); got != http.StatusOK {
		t.Errorf("after the schema is applied: %d, want 200", got)
	}
}

func TestPrepareStopsWhenCancelled(t *testing.T) {
	db := open(t, dbtest.Down(t, dbtest.Server(t)), long)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		db.Prepare(ctx, slog.New(slog.DiscardHandler), testSchema)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond) // long enough for a first failed attempt
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Prepare did not stop within 5 seconds of being cancelled")
	}
	if db.ready.Load() {
		t.Error("ready without a database")
	}
}

func TestFromEnv(t *testing.T) {
	set := map[string]string{"PGHOST": "db.example", "PGPORT": "5433", "PGUSER": "inventory", "PGPASSWORD": "hunter2", "PGDATABASE": "inventory"}
	for name, value := range set {
		t.Setenv(name, value)
	}
	config, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if c := config.ConnConfig; c.Host != "db.example" || c.Port != 5433 || c.User != "inventory" || c.Password != "hunter2" || c.Database != "inventory" || c.TLSConfig != nil {
		t.Error("the settings are not the ones in the environment")
	}

	t.Setenv("PGPASSWORD", "")
	if _, err := FromEnv(); err == nil || !strings.Contains(err.Error(), "PGPASSWORD") {
		t.Errorf("without a password: %v, want an error that names PGPASSWORD", err)
	}
	t.Setenv("PGPASSWORD", "hunter2")
	t.Setenv("PGPORT", "nonsense")
	if _, err := FromEnv(); err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("bad port: %v, want an error without the password", err)
	}
}

func TestPasswordIsNotInErrors(t *testing.T) {
	config := dbtest.Down(t, dbtest.Server(t))
	config.ConnConfig.Password = "hunter2"
	db := open(t, config, long)
	for _, err := range []error{db.InTx(t.Context(), insert(1)), db.apply(t.Context(), testSchema)} {
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("got %v, want an error without the password", err)
		}
	}
}

// shop/deploy/postgres-init.sql must keep the two services apart.
func TestRolesAreKeptApart(t *testing.T) {
	passwords := map[string]string{
		"inventory": os.Getenv("INVENTORY_DB_PASSWORD"),
		"payments":  os.Getenv("PAYMENTS_DB_PASSWORD"),
	}
	server := dbtest.Server(t)
	for role, password := range passwords {
		if password == "" {
			t.Fatalf(`no password for %s in the environment; run "make test"`, role)
		}
		for _, name := range []string{"inventory", "payments", "postgres", "template1"} {
			config := server.Copy().ConnConfig
			config.User, config.Password, config.Database = role, password, name
			conn, err := pgx.ConnectConfig(t.Context(), config)
			if role != name {
				if err == nil {
					t.Errorf("%s can connect to the database %s", role, name)
					_ = conn.Close(t.Context())
				} else if !strings.Contains(err.Error(), "permission denied") {
					t.Errorf("%s to the database %s: %v, want permission denied", role, name, err)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s cannot connect to its own database: %v", role, err)
				continue
			}
			var super bool
			err = conn.QueryRow(t.Context(), "SELECT rolsuper OR rolcreaterole OR rolcreatedb OR rolbypassrls FROM pg_roles WHERE rolname = current_user").Scan(&super)
			if err != nil || super {
				t.Errorf("%s: has special rights = %v, %v", role, super, err)
			}
			_ = conn.Close(t.Context())
		}
	}
}
