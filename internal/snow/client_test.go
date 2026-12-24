package snow

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestClient starts a server that runs handler and returns a client for it.
func newTestClient(t *testing.T, timeout time.Duration, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, timeout)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// reply returns a handler that always sends the same response. An empty total
// means no X-Total-Count header.
func reply(status int, total, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if total != "" {
			w.Header().Set("X-Total-Count", total)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestListSendsQuery(t *testing.T) {
	c := newTestClient(t, time.Second, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if want := "/api/now/table/change_request"; r.URL.Path != want {
			t.Errorf("path = %q, want %q", r.URL.Path, want)
		}
		if got, want := r.URL.Query().Get("sysparm_query"), "cmdb_ci=abc^work_start<=2026-12-17 00:00:00"; got != want {
			t.Errorf("sysparm_query = %q, want %q", got, want)
		}
		reply(200, "2", `{"result": [{"number": "A"}, {"number": "B"}]}`)(w, r)
	})

	got, err := c.List(t.Context(), Query{"change_request", []Condition{
		{"cmdb_ci", "=", "abc"}, {"work_start", "<=", "2026-12-17 00:00:00"},
	}})
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if len(got) != 2 || string(got[0]) != `{"number": "A"}` {
		t.Errorf("List = %s, want the two records as sent", got)
	}
}

func TestListEmptyIsNotAnError(t *testing.T) {
	c := newTestClient(t, time.Second, reply(200, "0", `{"result": []}`))
	got, err := c.List(t.Context(), Query{Table: "incident"})
	if err != nil || len(got) != 0 {
		t.Errorf("List = %v, %v; want no records and no error", got, err)
	}
}

func TestListErrors(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		wantErr string
	}{
		{"error in ServiceNow's shape", reply(400, "", `{"error": {"message": "Invalid request", "detail": "bad date"}, "status": "failure"}`), "400 Bad Request: Invalid request: bad date"},
		{"error page that is not JSON", reply(503, "", `<html>down</html>`), "503 Service Unavailable"},
		{"missing table", reply(404, "", `{}`), "404 Not Found"},
		{"200 with an error inside", reply(200, "0", `{"result": [], "error": {"message": "Transaction cancelled", "detail": "too slow"}}`), "Transaction cancelled"},
		{"broken JSON", reply(200, "1", `{"result": [{"number"`), "not the JSON we expect"},
		{"login page", reply(200, "1", `<html>log in</html>`), "not the JSON we expect"},
		{"no result", reply(200, "0", `{}`), `no "result" list`},
		{"null result", reply(200, "0", `{"result": null}`), `no "result" list`},
		{"cut-off list", reply(200, "5", `{"result": [{}, {}]}`), "got 2 records, but X-Total-Count is 5"},
		{"no total", reply(200, "", `{"result": []}`), "cannot tell if the list is complete"},
		{"too big", reply(200, "0", `{"result": []}`+strings.Repeat(" ", maxBody)), "bigger than"},
		{"connection cut part-way", func(w http.ResponseWriter, _ *http.Request) {
			// Promise more bytes than are sent; Go then closes the connection.
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte(`{"result": []}`))
		}, "unexpected EOF"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, 5*time.Second, tt.handler)
			got, err := c.List(t.Context(), Query{Table: "change_request"})
			if err == nil {
				t.Fatalf("List = %s and no error, want an error containing %q", got, tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
			if errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("error = %q counts as a timeout, but should not", err)
			}
		})
	}
}

func TestListTimesOut(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"no answer", func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done() // wait until the client gives up
		}},
		{"stops half-way", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"result": [`))
			w.(http.Flusher).Flush() // send what we have so far
			<-r.Context().Done()
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, 50*time.Millisecond, tt.handler)
			_, err := c.List(t.Context(), Query{Table: "change_request"})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("error = %v, want context.DeadlineExceeded", err)
			}
		})
	}
}

func TestListRefusesCaret(t *testing.T) {
	c := newTestClient(t, time.Second, func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("a request was sent, want none")
	})
	_, err := c.List(t.Context(), Query{"cmdb_ci_service", []Condition{{"name", "=", "a^ORname=b"}}})
	if err == nil || !strings.Contains(err.Error(), "must not contain ^") {
		t.Errorf("error = %v, want one about ^", err)
	}
}

func TestNewRejectsBadURL(t *testing.T) {
	for _, u := range []string{"", "127.0.0.1:8080", "localhost", "ftp://host", "http://"} {
		if _, err := New(u, time.Second); err == nil {
			t.Errorf("New(%q) returned no error, want one", u)
		}
	}
}
