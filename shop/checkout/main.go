// Command checkout places orders: it reserves the stock, then charges the
// customer. If the charge fails, it releases the stock.
//
// Usage:
//
//	checkout [-addr 127.0.0.1:8092] [-inventory-url http://127.0.0.1:8094] [-payments-url http://127.0.0.1:8093]
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/bayesianHimanshu/nidana/internal/serve"
	"github.com/bayesianHimanshu/nidana/shop/internal/call"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
	"github.com/bayesianHimanshu/nidana/shop/internal/timeout"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8092", "address to listen on; use :8092 to listen on every interface")
	inventoryURL := flag.String("inventory-url", "http://127.0.0.1:8094", "base URL of inventory")
	paymentsURL := flag.String("payments-url", "http://127.0.0.1:8093", "base URL of payments")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "checkout")

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, log, *addr, *inventoryURL, *paymentsURL)
	stop()
	if err != nil {
		log.Error("checkout stopped", "error", err)
		os.Exit(1)
	}
}

// run serves checkout on addr until ctx is cancelled.
func run(ctx context.Context, log *slog.Logger, addr, inventoryURL, paymentsURL string) error {
	m := metrics.New()
	calls := call.NewMetrics(m.Registry)
	inventory, err := call.New("inventory", inventoryURL, calls)
	if err != nil {
		return err
	}
	payments, err := call.New("payments", paymentsURL, calls)
	if err != nil {
		return err
	}
	s := &server{
		inventory:      inventory,
		payments:       payments,
		reserveTimeout: timeout.Reserve,
		chargeTimeout:  timeout.Charge,
		releaseTimeout: timeout.Release,
		metrics:        m,
		orders:         newOrderCounter(m.Registry),
		log:            log,
	}
	return serve.Run(ctx, log, "checkout", addr, s.routes(), "inventory_url", inventoryURL, "payments_url", paymentsURL)
}
