// Command collector-logs is a read-only service that reports which messages the pods
// of a service of the shop wrote to their logs, how often, and when first and last.
// It asks the Kubernetes API.
//
// Usage, on your own machine beside "make proxy-logs", and in the cluster:
//
//	collector-logs [-addr 127.0.0.1:8084] [-kube-url http://127.0.0.1:8001] [-namespace shop]
//	collector-logs -addr :8084 -kube-url https://kubernetes.default.svc -token-file <file> -ca-file <file>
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
	"github.com/bayesianHimanshu/nidana/internal/kube"
	"github.com/bayesianHimanshu/nidana/internal/serve"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8084", "address to listen on; use :8084 to listen on every interface")
	kubeURL := flag.String("kube-url", "http://127.0.0.1:8001", "base URL of the Kubernetes API, or of kubectl proxy")
	namespace := flag.String("namespace", "shop", "the namespace that the services are in")
	tokenFile := flag.String("token-file", "", "`file` with our token; needed for an https URL, and refused for http")
	caFile := flag.String("ca-file", "", "`file` with the CA of the Kubernetes API; needed for an https URL")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, log, *addr, *kubeURL, *namespace, *tokenFile, *caFile)
	stop()
	if err != nil {
		log.Error("collector-logs stopped", "error", err)
		os.Exit(1)
	}
}

// run serves the collector on addr until ctx is cancelled. It does not need the
// Kubernetes API to start.
func run(ctx context.Context, log *slog.Logger, addr, kubeURL, namespace, tokenFile, caFile string) error {
	client, err := kube.New(kubeURL, namespace, tokenFile, caFile)
	if err != nil {
		return err
	}
	c := &logs{kube: client, timeout: totalTimeout, now: time.Now}
	return serve.Run(ctx, log, "collector-logs", addr, collector.NewHandler(c, log), "kube_url", kubeURL)
}
