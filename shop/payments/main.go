// Command payments charges customers for their orders. No real money moves.
//
// Usage:
//
//	payments [-addr 127.0.0.1:8093]
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/bayesianHimanshu/nidana/internal/serve"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8093", "address to listen on; use :8093 to listen on every interface")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "payments")

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	s := &server{ledger: newLedger(), log: log}
	err := serve.Run(ctx, log, "payments", *addr, s.routes())
	stop()
	if err != nil {
		log.Error("payments stopped", "error", err)
		os.Exit(1)
	}
}
