// Command inventory keeps count of the shop's stock and holds it for orders.
//
// Usage:
//
//	inventory [-addr 127.0.0.1:8094]
//
// It keeps its data in Postgres, and reads how to connect from the environment:
// PGHOST, PGPORT, PGUSER, PGPASSWORD and PGDATABASE.
package main

import (
	"context"
	_ "embed" // for go:embed below
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/bayesianHimanshu/nidana/internal/serve"
	"github.com/bayesianHimanshu/nidana/shop/internal/database"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
	"github.com/bayesianHimanshu/nidana/shop/internal/timeout"
)

// The compiler puts the contents of schema.sql in this variable.
//
//go:embed schema.sql
var schema string

func main() {
	addr := flag.String("addr", "127.0.0.1:8094", "address to listen on; use :8094 to listen on every interface")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "inventory")

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, log, *addr)
	stop()
	if err != nil {
		log.Error("inventory stopped", "error", err)
		os.Exit(1)
	}
}

// run serves until ctx is cancelled. It listens at once, also if Postgres is
// down, and prepares the database at the same time.
func run(ctx context.Context, log *slog.Logger, addr string) error {
	config, err := database.FromEnv()
	if err != nil {
		return err
	}
	m := metrics.New()
	db, err := database.Open(config, timeout.StockDB, m.Registry)
	if err != nil {
		return err
	}
	defer db.Close()

	// If the server fails, such as because its port is busy, cancel stops the
	// preparing too.
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { db.Prepare(ctx, log, schema) })

	s := &server{db: db, stock: &stock{db: db}, metrics: m, log: log}
	err = serve.Run(ctx, log, "inventory", addr, s.routes())
	cancel()
	wg.Wait()
	return err
}
