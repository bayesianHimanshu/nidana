// Package serve runs an HTTP server the same way for every program in this
// repository: with timeouts, a log line for each request and a clean stop.
package serve

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// Run serves handler on addr until ctx is cancelled, then shuts down cleanly.
// name is the program's name. attrs are extra key and value pairs for the log
// line that says the server is listening.
func Run(ctx context.Context, log *slog.Logger, name, addr string, handler http.Handler, attrs ...any) error {
	srv := &http.Server{
		Handler: logRequests(log, handler),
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
	log.With("addr", ln.Addr().String()).Info(name+" listening", attrs...)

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

// requestIDHeader names the request a response belongs to. Programs that use
// request IDs set it on their responses.
const requestIDHeader = "X-Request-ID"

// logRequests logs one line for every request, after it is answered. It skips
// the routine ones that succeed: Kubernetes checks health and readiness several
// times a minute, and Prometheus asks for metrics. They would bury the lines
// that matter.
func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if isRoutine(r.URL.Path) && rec.status < 400 {
			return
		}

		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"query", r.URL.RawQuery,
			"status", rec.status,
			"duration", time.Since(start).String(), // such as "1.2ms", not nanoseconds
		}
		if id := w.Header().Get(requestIDHeader); id != "" {
			attrs = append(attrs, "request_id", id)
		}
		log.Info("request", attrs...)
	})
}

// isRoutine reports whether path is one that machines ask for all the time.
func isRoutine(path string) bool {
	return path == "/healthz" || path == "/readyz" || path == "/metrics"
}
