// Command collector-changes is a read-only service that reports recent changes to a service, such as releases and config edits.
// It looks them up in ServiceNow, or in fakesnow, its stand-in.
//
// Usage:
//
//	collector-changes [-addr 127.0.0.1:8081] [-snow-url http://127.0.0.1:8080]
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
	"github.com/bayesianHimanshu/nidana/internal/serve"
	"github.com/bayesianHimanshu/nidana/internal/snow"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8081", "address to listen on; use :8081 to listen on every interface")
	snowURL := flag.String("snow-url", "http://127.0.0.1:8080", "base URL of ServiceNow")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, log, *addr, *snowURL)
	stop()
	if err != nil {
		log.Error("collector-changes stopped", "error", err)
		os.Exit(1)
	}
}

// run serves the collector on addr until ctx is cancelled.
func run(ctx context.Context, log *slog.Logger, addr, snowURL string) error {
	client, err := snow.New(snowURL, snow.DefaultTimeout)
	if err != nil {
		return err
	}
	c := &changes{snow: client, now: time.Now}
	return serve.Run(ctx, log, "collector-changes", addr, collector.NewHandler(c, log), "snow_url", snowURL)
}
