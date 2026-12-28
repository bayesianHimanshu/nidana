// Command collector-metrics is a read-only service that reports the state of a
// service of the shop and its most important numbers, now and usually. It asks
// Prometheus.
//
// Usage:
//
//	collector-metrics [-addr 127.0.0.1:8083] [-prometheus-url http://127.0.0.1:9090]
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/prom"
	"github.com/bayesianHimanshu/nidana/internal/serve"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8083", "address to listen on; use :8083 to listen on every interface")
	prometheusURL := flag.String("prometheus-url", "http://127.0.0.1:9090", "base URL of Prometheus")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, log, *addr, *prometheusURL)
	stop()
	if err != nil {
		log.Error("collector-metrics stopped", "error", err)
		os.Exit(1)
	}
}

// run serves the collector on addr until ctx is cancelled. It does not need
// Prometheus to start.
func run(ctx context.Context, log *slog.Logger, addr, prometheusURL string) error {
	client, err := prom.New(prometheusURL, prom.DefaultTimeout)
	if err != nil {
		return err
	}
	c := &metrics{prom: client, now: time.Now}
	return serve.Run(ctx, log, "collector-metrics", addr, collector.NewHandler(c, log), "prometheus_url", prometheusURL)
}
