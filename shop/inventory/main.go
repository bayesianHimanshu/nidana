// Command inventory keeps count of the shop's stock and holds it for orders.
//
// Usage:
//
//	inventory [-addr 127.0.0.1:8094]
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
	addr := flag.String("addr", "127.0.0.1:8094", "address to listen on; use :8094 to listen on every interface")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "inventory")

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	s := &server{stock: newStock(startingStock), log: log}
	err := serve.Run(ctx, log, "inventory", *addr, s.routes())
	stop()
	if err != nil {
		log.Error("inventory stopped", "error", err)
		os.Exit(1)
	}
}
