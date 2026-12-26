package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRunStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, slog.New(slog.DiscardHandler), "test", "127.0.0.1:0", http.NotFoundHandler()) }()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop within 5 seconds of being cancelled")
	}
}

func TestRunReportsBusyPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	// If Run wrongly starts serving, the timeout stops it so the test fails
	// instead of hanging.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err = Run(ctx, slog.New(slog.DiscardHandler), "test", ln.Addr().String(), http.NotFoundHandler())
	if err == nil {
		t.Error("Run on a busy port returned nil, want an error")
	}
}

func TestLogRequests(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	h := logRequests(log, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/x?a=1", nil))

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("log line is not JSON: %v: %s", err, buf.String())
	}
	if line["msg"] != "request" || line["path"] != "/x" || line["query"] != "a=1" || line["status"] != float64(http.StatusTeapot) {
		t.Errorf("log line = %v, want msg=request path=/x query=a=1 status=418", line)
	}
}

func TestLogRequestsSkipsRoutineOnes(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		status int
		logged bool
	}{
		{"health check that succeeds", "/healthz", http.StatusOK, false},
		{"health check that fails", "/healthz", http.StatusServiceUnavailable, true},
		{"readiness check that succeeds", "/readyz", http.StatusOK, false},
		{"readiness check that fails", "/readyz", http.StatusServiceUnavailable, true},
		{"scrape that succeeds", "/metrics", http.StatusOK, false},
		{"scrape that fails", "/metrics", http.StatusInternalServerError, true},
		{"health check with the wrong method", "/healthz", http.StatusMethodNotAllowed, true},
		{"any other path", "/collect", http.StatusOK, true},
		{"path that only starts the same", "/healthz/x", http.StatusOK, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			h := logRequests(slog.New(slog.NewJSONHandler(&buf, nil)), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			}))
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", tt.path, nil))

			if logged := buf.Len() > 0; logged != tt.logged {
				t.Errorf("logged = %v, want %v; log: %s", logged, tt.logged, buf.String())
			}
		})
	}
}

func TestLogRequestsIncludesRequestID(t *testing.T) {
	for _, id := range []string{"", "abc123"} {
		var buf bytes.Buffer
		h := logRequests(slog.New(slog.NewJSONHandler(&buf, nil)), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if id != "" {
				w.Header().Set("X-Request-ID", id)
			}
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/x", nil))

		var line map[string]any
		if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
			t.Fatalf("log line is not JSON: %v: %s", err, buf.String())
		}
		got, found := line["request_id"]
		if found != (id != "") || (found && got != id) {
			t.Errorf("response with ID %q: request_id = %v (found %v)", id, got, found)
		}
	}
}
