package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// fake is a Collector that returns fixed results and remembers the request.
type fake struct {
	evidence []incident.Evidence
	err      error
	got      *Request // nil until Collect is called
}

func (f *fake) Name() string { return "fake" }

func (f *fake) Collect(_ context.Context, req Request) ([]incident.Evidence, error) {
	f.got = &req
	return f.evidence, f.err
}

// get sends a GET for target to a handler for f.
func get(f *fake, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	NewHandler(f, slog.New(slog.DiscardHandler)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

const goodTarget = "/collect?service=checkout&since=2026-12-17T00:00:00Z&until=2026-12-24T05:30:00%2B05:30"

func TestCollectPassesRequest(t *testing.T) {
	f := &fake{evidence: []incident.Evidence{{Collector: "fake", Query: "a<=b", Raw: json.RawMessage(`{"x":1}`)}}}
	rec := get(f, goodTarget)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body)
	}

	since := time.Date(2026, time.December, 17, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, time.December, 24, 0, 0, 0, 0, time.UTC)
	if f.got.Service != "checkout" || !f.got.Since.Equal(since) || !f.got.Until.Equal(until) {
		t.Errorf("request = %+v, want checkout from %v to %v", *f.got, since, until)
	}
	for _, want := range []string{`{"collector":"fake","evidence":[{"id":"",`, `"query":"a<=b"`, `"raw":{"x":1}`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("body = %s, want it to contain %s", rec.Body, want)
		}
	}
}

func TestCollectFoundNothing(t *testing.T) {
	rec := get(&fake{}, goodTarget)
	want := `{"collector":"fake","evidence":[]}` + "\n"
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("got %d %s, want 200 %s", rec.Code, rec.Body, want)
	}
}

func TestCollectErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"unknown service", ErrUnknownService, http.StatusNotFound},
		{"source failed", errors.New("connection refused"), http.StatusBadGateway},
		{"source too slow", fmt.Errorf("asking: %w", context.DeadlineExceeded), http.StatusGatewayTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(&fake{err: tt.err}, goodTarget)
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
			if body := rec.Body.String(); !strings.Contains(body, `"error":"`) || strings.Contains(body, "evidence") {
				t.Errorf("body = %s, want an error and no evidence", body)
			}
		})
	}
}

func TestBadParameters(t *testing.T) {
	const window = "&since=2026-12-17T00:00:00Z&until=2026-12-24T00:00:00Z"

	tests := []struct {
		name    string
		query   string
		wantErr string
	}{
		{"nothing", "", `\"service\" is missing`},
		{"no service", "since=2026-12-17T00:00:00Z&until=2026-12-24T00:00:00Z", `\"service\" is missing`},
		{"empty service", "service=" + window, `\"service\" is missing`},
		{"two services", "service=a&service=b" + window, "given 2 times"},
		{"service with ^", "service=a%5EORname=b" + window, "not a valid name"},
		{"no since", "service=a&until=2026-12-24T00:00:00Z", `\"since\" is missing`},
		{"no until", "service=a&since=2026-12-17T00:00:00Z", `\"until\" is missing`},
		{"since is a word", "service=a&since=yesterday&until=2026-12-24T00:00:00Z", "since must be an RFC 3339 time"},
		{"until without a zone", "service=a&since=2026-12-17T00:00:00Z&until=2026-12-24T00:00:00", "until must be an RFC 3339 time"},
		{"since after until", "service=a&since=2026-12-24T00:00:01Z&until=2026-12-24T00:00:00Z", "since must not be after until"},
		{"unknown parameter", "service=a&limit=1" + window, `unsupported parameter \"limit\"`},
		{"bad escape", "service=%zz" + window, "bad query string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fake{}
			rec := get(f, "/collect?"+tt.query)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), tt.wantErr) {
				t.Errorf("body = %s, want it to contain %s", rec.Body, tt.wantErr)
			}
			if f.got != nil {
				t.Error("Collect was called with a bad request")
			}
		})
	}
}

func TestOnlyGET(t *testing.T) {
	rec := httptest.NewRecorder()
	NewHandler(&fake{}, slog.New(slog.DiscardHandler)).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, goodTarget, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /collect = %d, want 405", rec.Code)
	}
}

func TestHealth(t *testing.T) {
	// Healthy even though the source is failing.
	rec := get(&fake{err: errors.New("down")}, "/healthz")
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Errorf("GET /healthz = %d %q, want 200 \"ok\\n\"", rec.Code, rec.Body)
	}
}
