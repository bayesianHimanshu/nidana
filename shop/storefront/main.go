// Command storefront is the only service customers call. It lists the products
// and takes orders.
//
// Usage:
//
//	storefront [-addr 127.0.0.1:8090] [-catalog-url http://127.0.0.1:8091] [-checkout-url http://127.0.0.1:8092]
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
	addr := flag.String("addr", "127.0.0.1:8090", "address to listen on; use :8090 to listen on every interface")
	catalogURL := flag.String("catalog-url", "http://127.0.0.1:8091", "base URL of catalog")
	checkoutURL := flag.String("checkout-url", "http://127.0.0.1:8092", "base URL of checkout")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "storefront")

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, log, *addr, *catalogURL, *checkoutURL)
	stop()
	if err != nil {
		log.Error("storefront stopped", "error", err)
		os.Exit(1)
	}
}

// run serves storefront on addr until ctx is cancelled.
func run(ctx context.Context, log *slog.Logger, addr, catalogURL, checkoutURL string) error {
	m := metrics.New()
	calls := call.NewMetrics(m.Registry)
	catalog, err := call.New("catalog", catalogURL, calls)
	if err != nil {
		return err
	}
	checkout, err := call.New("checkout", checkoutURL, calls)
	if err != nil {
		return err
	}
	s := &server{
		catalog:         catalog,
		checkout:        checkout,
		catalogTimeout:  timeout.Catalog,
		checkoutTimeout: timeout.Checkout,
		metrics:         m,
		log:             log,
	}
	return serve.Run(ctx, log, "storefront", addr, s.routes(), "catalog_url", catalogURL, "checkout_url", checkoutURL)
}
