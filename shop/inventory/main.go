// Command inventory keeps count of the shop's stock and holds it for orders.
//
// Usage:
//
//	inventory [-addr 127.0.0.1:8094] [-restock-every 60s]
//
// With -restock-every, it regularly brings products that are below their
// starting count back up to it. Without it, stock only goes down.
//
// It keeps its data in Postgres, and reads how to connect from the environment:
// PGHOST, PGPORT, PGUSER, PGPASSWORD and PGDATABASE.
package main

import (
	"context"
	_ "embed" // for go:embed below
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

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
	restockEvery := flag.Duration("restock-every", 0, "how often to bring products back up to their starting count, such as 60s; 0 means never")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "inventory")

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, log, *addr, *restockEvery)
	stop()
	if err != nil {
		log.Error("inventory stopped", "error", err)
		os.Exit(1)
	}
}

// run serves until ctx is cancelled. It listens at once, also if Postgres is
// down, and prepares the database at the same time.
func run(ctx context.Context, log *slog.Logger, addr string, restockEvery time.Duration) error {
	if restockEvery < 0 {
		return errors.New("-restock-every must not be negative")
	}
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

	s := &server{db: db, stock: &stock{db: db}, metrics: m, log: log}

	// If the server fails, such as because its port is busy, cancel stops the
	// work in the background too.
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { s.background(ctx, restockEvery) })

	err = serve.Run(ctx, log, "inventory", addr, s.routes())
	cancel()
	wg.Wait()
	return err
}

// background prepares the database and then, if restockEvery is not 0, restocks
// until ctx is cancelled. Before the tables exist there is nothing to restock.
func (s *server) background(ctx context.Context, restockEvery time.Duration) {
	s.db.Prepare(ctx, s.log, schema)
	if restockEvery > 0 {
		s.stock.restockEvery(ctx, s.log, restockEvery)
	}
}
