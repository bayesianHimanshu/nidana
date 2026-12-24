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
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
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

// run loads the data, serves it on addr until ctx is cancelled, then shuts
// down cleanly. now is the moment the data's relative times count back from.
func run(ctx context.Context, log *slog.Logger, addr string, now time.Time) error {
	tables, err := load(seedJSON, now)
	if err != nil {
		return fmt.Errorf("loading data: %w", err)
	}
	s := &server{tables: tables, log: log}

	srv := &http.Server{
		Handler: logRequests(log, s.routes()),
		// Timeouts stop a slow or stuck client from holding a connection open forever.
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	// Listen first, so a busy port is reported here as an error.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	log.Info("fakesnow listening", "addr", ln.Addr().String(), "changes", len(tables["change_request"].records))

	// Serve blocks until the server stops, so it runs in its own goroutine
	// and sends its result on serveErr.
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		return err // the server failed on its own
	case <-ctx.Done():
	}

	// Let requests in progress finish, but give up after 10 seconds.
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutting down: %w", err)
	}
	// After Shutdown, Serve returns http.ErrServerClosed, which is expected.
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Info("stopped")
	return nil
}

// statusRecorder wraps a ResponseWriter to remember the status code sent.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// logRequests logs one line for every request, after it is answered.
func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"query", r.URL.RawQuery,
			"status", rec.status,
			"duration", time.Since(start).String(), // such as "1.2ms", not nanoseconds
		)
	})
}
