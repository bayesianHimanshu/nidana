// Command traffic behaves like the shop's customers. It visits storefront at a
// steady rate, and calls nothing else.
//
// Usage:
//
//	traffic -storefront-url http://127.0.0.1:8090 [-rate 2] [-max-waiting 50] [-seed 0]
//
// Every visit lists the products. About one in five then orders one or two of
// one product, and about 2% of those orders use a card that is declined.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// maxRate is far more than one shop needs. It mostly catches typing mistakes.
const maxRate = 1000

func main() {
	storefrontURL := flag.String("storefront-url", "", "base URL of storefront (required)")
	rate := flag.Float64("rate", 2, "visits a second")
	maxWaiting := flag.Int("max-waiting", 50, "the most visits that may wait for the shop at once; more are skipped")
	seed := flag.Uint64("seed", 0, "makes the same random choices each time; 0 makes up a seed and logs it")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "traffic")
	if err := check(*storefrontURL, *rate, *maxWaiting); err != nil {
		fmt.Fprintln(os.Stderr, "traffic:", err)
		flag.Usage()
		os.Exit(2)
	}
	if *seed == 0 {
		*seed = rand.Uint64()
	}

	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM, which is how
	// Kubernetes asks a program to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Info("visiting", "storefront_url", *storefrontURL, "rate", *rate, "max_waiting", *maxWaiting, "seed", *seed)
	c := &customer{baseURL: *storefrontURL, http: newHTTPClient()}
	t := &traffic{
		interval:   time.Duration(float64(time.Second) / *rate),
		maxWaiting: *maxWaiting,
		random:     rand.New(rand.NewPCG(*seed, 0)),
		visit:      c.visit,
		log:        log,
	}
	t.run(ctx)
	log.Info("stopped")
}

// check returns an error if a flag has a value we cannot use.
func check(storefrontURL string, rate float64, maxWaiting int) error {
	if storefrontURL == "" {
		return errors.New("-storefront-url is required")
	}
	u, err := url.Parse(storefrontURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("-storefront-url: %q must look like http://host:port", storefrontURL)
	}
	if !(rate > 0 && rate <= maxRate) { // written this way, it also refuses NaN
		return fmt.Errorf("-rate must be more than 0 and at most %d", maxRate)
	}
	if maxWaiting < 1 {
		return errors.New("-max-waiting must be at least 1")
	}
	return nil
}
