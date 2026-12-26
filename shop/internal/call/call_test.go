package call

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

func newClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	c, err := New("payments", baseURL)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDoFailures(t *testing.T) {
	const wait = 100 * time.Millisecond
	tests := []struct {
		name          string
		handler       http.HandlerFunc
		kind          Kind
		mayHaveWorked bool
		reply         int
	}{
		{"declined", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = io.WriteString(w, `{"error":"payment_declined"}`)
		}, Refused, false, http.StatusBadGateway},
		{"internal error", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}, Refused, true, http.StatusBadGateway},
		{"down, and says so", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":"service_down"}`)
		}, Refused, false, http.StatusServiceUnavailable},
		{"503 that is not ours", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}, Refused, true, http.StatusBadGateway},
		{"success that is not JSON", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "hello")
		}, BadAnswer, true, http.StatusBadGateway},
		{"connection cut after sending", func(http.ResponseWriter, *http.Request) {
			panic(http.ErrAbortHandler) // makes the server drop the connection
		}, Cut, true, http.StatusBadGateway},
		{"too slow", func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		}, TimedOut, true, http.StatusGatewayTimeout},
		{"too slow halfway through the answer", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, `{"charge_id":`)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}, TimedOut, true, http.StatusGatewayTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()

			var out api.Charge
			err := newClient(t, srv.URL).Do(t.Context(), wait, "POST", "/charges", api.ChargeRequest{}, &out)
			if err == nil {
				t.Fatal("Do returned nil, want an error")
			}
			if err.Kind != tt.kind || err.MayHaveWorked() != tt.mayHaveWorked {
				t.Errorf("Kind = %d, MayHaveWorked = %v; want %d, %v (%v)", err.Kind, err.MayHaveWorked(), tt.kind, tt.mayHaveWorked, err)
			}
			if status, _, _ := err.Reply(); status != tt.reply {
				t.Errorf("Reply status = %d, want %d", status, tt.reply)
			}
		})
	}
}

func TestDoWhenTheServiceIsDown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing listens there now

	err := newClient(t, srv.URL).Do(t.Context(), time.Second, "GET", "/", nil, nil)
	if err == nil || err.Kind != NotSent || err.MayHaveWorked() {
		t.Fatalf("Do = %v, want an error of kind NotSent", err)
	}
	if status, code, _ := err.Reply(); status != http.StatusServiceUnavailable || code != api.ServiceDown {
		t.Errorf("Reply = %d %s, want 503 %s", status, code, api.ServiceDown)
	}
}

// A service whose machine is gone does not refuse connections; it says nothing.
func TestDoWhenNothingAnswersTheConnection(t *testing.T) {
	c := newClient(t, "http://payments.example")
	c.HTTP = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}

	err := c.Do(t.Context(), 50*time.Millisecond, "GET", "/", nil, nil)
	if err == nil || err.Kind != NotSent || err.MayHaveWorked() {
		t.Fatalf("Do = %v, want an error of kind NotSent", err)
	}
}

func TestDoWhenTheCallerHangsUp(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()

	err := newClient(t, srv.URL).Do(ctx, time.Minute, "GET", "/", nil, nil)
	if err == nil || err.Kind != Cancelled || !err.MayHaveWorked() {
		t.Fatalf("Do = %v, want an error of kind Cancelled that may have worked", err)
	}
}

func TestDoPassesOnTheRequestID(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.Header.Get(web.RequestIDHeader)
	}))
	defer srv.Close()
	c := newClient(t, srv.URL)

	var sent string
	h := web.NewRequestID(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		sent = web.RequestID(r.Context())
		if err := c.Do(r.Context(), time.Second, "GET", "/", nil, nil); err != nil {
			t.Error(err)
		}
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if got == "" || got != sent {
		t.Errorf("the service got ID %q, want %q", got, sent)
	}
}

func TestNewRefusesBadURLs(t *testing.T) {
	for _, u := range []string{"", "payments:8093", "ftp://payments", "http://"} {
		if _, err := New("payments", u); err == nil {
			t.Errorf("New(%q) = nil error, want one", u)
		}
	}
}
