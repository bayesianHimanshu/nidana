// Package dbtest gives tests a real, empty Postgres database.
package dbtest

import (
	"context"
	"crypto/rand"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// urlName is the environment variable with the URL of a Postgres superuser.
// "make test" sets it, after it has started a Postgres.
const urlName = "SHOP_TEST_DATABASE_URL"

// Server returns how to connect to the test server as its superuser. Without a
// server the test fails. It is not skipped, because nobody would notice.
func Server(t *testing.T) *pgxpool.Config {
	t.Helper()
	url := os.Getenv(urlName)
	if url == "" {
		t.Fatalf(`this test needs a real Postgres. Run "make test", which starts one, or set %s to the URL of one`, urlName)
	}
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	return config
}

// New makes a database for one test, and deletes it when the test ends.
func New(t *testing.T) *pgxpool.Config {
	t.Helper()
	server := Server(t)

	// A name cannot be a query parameter, so make one that is safe to put in
	// the statement: letters and digits only.
	name := "test_" + strings.ToLower(rand.Text())
	exec(t, server, "CREATE DATABASE "+name)
	t.Cleanup(func() { exec(t, server, "DROP DATABASE "+name+" WITH (FORCE)") })

	config := server.Copy()
	config.ConnConfig.Database = name
	return config
}

// Connect returns a connection of its own, beside the ones the code under test
// uses. It is closed when the test ends.
func Connect(t *testing.T, config *pgxpool.Config) *pgx.Conn {
	t.Helper()
	conn, err := pgx.ConnectConfig(t.Context(), config.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// Down returns config with an address where nothing listens.
func Down(t *testing.T, config *pgxpool.Config) *pgxpool.Config {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	config = config.Copy()
	config.ConnConfig.Host = "127.0.0.1"
	config.ConnConfig.Port = uint16(ln.Addr().(*net.TCPAddr).Port)
	config.ConnConfig.Fallbacks = nil
	return config
}

func exec(t *testing.T, config *pgxpool.Config, sql string) {
	t.Helper()
	// Not t.Context(): that one is already cancelled during cleanup.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, config.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, sql); err != nil {
		t.Fatal(err)
	}
}

// DropConnectionAtCommit makes Postgres drop the connection of any transaction
// that inserted into table, at the moment it commits. The caller then cannot
// know whether the commit worked. table must be a name the test wrote itself.
func DropConnectionAtCommit(t *testing.T, config *pgxpool.Config, table string) {
	t.Helper()
	// A deferred trigger waits for the commit.
	exec(t, config, `
		CREATE FUNCTION drop_connection() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN PERFORM pg_terminate_backend(pg_backend_pid()); RETURN NULL; END $$;
		CREATE CONSTRAINT TRIGGER drop_connection AFTER INSERT ON `+table+`
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION drop_connection();`)
}
