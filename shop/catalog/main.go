// Command catalog is the shop's list of products and their prices.
//
// Usage:
//
//	catalog [-addr 127.0.0.1:8091]
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/bayesianHimanshu/nidana/internal/serve"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8091", "address to listen on; use :8091 to listen on every interface")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "catalog")

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	s := &server{products: products, metrics: metrics.New(), log: log}
	err := serve.Run(ctx, log, "catalog", *addr, s.routes())
	stop()
	if err != nil {
		log.Error("catalog stopped", "error", err)
		os.Exit(1)
	}
}
