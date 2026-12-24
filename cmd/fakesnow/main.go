// Command fakesnow is a small, read-only stand-in for ServiceNow. It serves
// made-up teams, services, dependencies, changes and incidents in the shape
// of ServiceNow's Table API, so a real instance could replace it later.
//
// There is no login yet: anyone who can reach it can read everything.
//
// Usage:
//
//	fakesnow [-addr 127.0.0.1:8080]
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/serve"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on; use :8080 to listen on every interface")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, log, *addr, time.Now())
	stop()
	if err != nil {
		log.Error("fakesnow stopped", "error", err)
		os.Exit(1)
	}
}

// run loads the data and serves it on addr until ctx is cancelled. now is
// the moment the data's relative times count back from.
func run(ctx context.Context, log *slog.Logger, addr string, now time.Time) error {
	tables, err := load(seedJSON, now)
	if err != nil {
		return fmt.Errorf("loading data: %w", err)
	}
	s := &server{tables: tables, log: log}

	return serve.Run(ctx, log, "fakesnow", addr, s.routes(), "changes", len(tables["change_request"].records))
}
