package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/snow"
)

// A window long before fixedNow. Ownership is current, so it makes no
// difference to the answer.
const target = "/collect?service=checkout&since=2020-01-01T00:00:00Z&until=2020-01-02T00:00:00Z"

const (
	checkout = `{"sys_id": "s1", "name": "checkout", "support_group": {"link": "x", "value": "t1"}}`
	teamOne  = `{"sys_id": "t1", "name": "Checkout", "email": "checkout-oncall@shop.example"}`
)

var fixedNow = time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)

// list returns a handler that answers like ServiceNow with these records.
func list(records ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Total-Count", fmt.Sprint(len(records)))
		_, _ = fmt.Fprintf(w, `{"result": [%s]}`, strings.Join(records, ","))
	}
}

// collect runs the real collector and its HTTP layer against a ServiceNow
// that answers with the given handlers, and returns the collector's response.
func collect(t *testing.T, target string, services, teams http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/now/table/cmdb_ci_service", services)
	mux.HandleFunc("GET /api/now/table/sys_user_group", teams)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client, err := snow.New(srv.URL, 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	o := &owners{snow: client, now: func() time.Time { return fixedNow }}
	rec := httptest.NewRecorder()
	collector.NewHandler(o, slog.New(slog.DiscardHandler)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func TestOwner(t *testing.T) {
	tests := []struct {
		name        string
		team        string
		wantContact string
	}{
		{"with a contact", teamOne, "checkout-oncall@shop.example"},
		{"without a contact", `{"sys_id": "t1", "name": "Checkout", "email": ""}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			teams := list(tt.team)
			rec := collect(t, target, list(checkout), func(w http.ResponseWriter, r *http.Request) {
				if got, want := r.URL.Query().Get("sysparm_query"), "sys_id=t1"; got != want {
					t.Errorf("sysparm_query = %q, want %q", got, want)
				}
				teams(w, r)
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body)
			}
			var body struct {
				Evidence []incident.Evidence `json:"evidence"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decoding body: %v", err)
			}
			if len(body.Evidence) != 1 {
				t.Fatalf("got %d pieces of evidence, want 1", len(body.Evidence))
			}

			e := body.Evidence[0]
			wantFact := incident.Fact{
				Kind:      incident.FactOwner,
				ServiceID: "checkout", // the name, not the sys_id "s1"
				Subject:   "Checkout",
				Value:     tt.wantContact,
				Time:      fixedNow,
				End:       nil, // ownership is current
			}
			if e.Fact != wantFact {
				t.Errorf("fact = %+v, want %+v", e.Fact, wantFact)
			}
			wantQuery := "cmdb_ci_service?sysparm_query=name=checkout then sys_user_group?sysparm_query=sys_id=t1"
			if e.ID != "" || e.Collector != "owners" || !e.Observed.Equal(fixedNow) || e.Query != wantQuery {
				t.Errorf("evidence = %+v, want no ID, collector owners, the fixed time and both queries", e)
			}
			var raw map[string]map[string]any
			if err := json.Unmarshal(e.Raw, &raw); err != nil {
				t.Fatalf("decoding raw: %v", err)
			}
			if raw["service"]["sys_id"] != "s1" || raw["team"]["sys_id"] != "t1" {
				t.Errorf("raw = %s, want the service and team records", e.Raw)
			}
		})
	}
}

func TestStatuses(t *testing.T) {
	// slow waits until the collector gives up.
	slow := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	broken := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Total-Count", "1")
		_, _ = w.Write([]byte(`{"result": [{"name"`))
	}
	failing := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
	cutOff := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Total-Count", "9")
		_, _ = fmt.Fprintf(w, `{"result": [%s]}`, teamOne)
	}

	tests := []struct {
		name     string
		services http.HandlerFunc
		teams    http.HandlerFunc
		want     int
		wantBody string
	}{
		{"no team set", list(`{"sys_id": "s1", "name": "checkout", "support_group": ""}`), list(), 200, `"evidence":[]`},
		{"no support_group field", list(`{"sys_id": "s1", "name": "checkout"}`), list(), 502, "no support_group field"},
		{"unknown service", list(), list(teamOne), 404, "unknown service"},
		{"service filter ignored", list(checkout, `{"sys_id": "s2", "name": "payments"}`), list(teamOne), 502, "ignored the filter"},
		{"service lookup slow", slow, list(teamOne), 504, "deadline"},
		{"team set but missing", list(checkout), list(), 502, "returned 0 teams"},
		{"team filter ignored", list(checkout), list(teamOne, `{"sys_id": "t2", "name": "Payments", "email": ""}`), 502, "returned 2 teams"},
		{"wrong team", list(checkout), list(`{"sys_id": "t2", "name": "Payments", "email": ""}`), 502, "ignored the filter"},
		{"team lookup slow", list(checkout), slow, 504, "deadline"},
		{"team lookup failing", list(checkout), failing, 502, "500"},
		{"broken JSON", list(checkout), broken, 502, "not the JSON"},
		{"cut-off result", list(checkout), cutOff, 502, "not complete"},
		{"team without a name", list(checkout), list(`{"sys_id": "t1", "email": "a@shop.example"}`), 502, "no name"},
		{"no email field", list(checkout), list(`{"sys_id": "t1", "name": "Checkout"}`), 502, "no email field"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := collect(t, target, tt.services, tt.teams)
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
			body := rec.Body.String()
			if !strings.Contains(body, tt.wantBody) {
				t.Errorf("body = %s, want it to contain %q", body, tt.wantBody)
			}
			if tt.want != http.StatusOK && strings.Contains(body, `"evidence"`) {
				t.Errorf("error body has evidence: %s", body)
			}
		})
	}
}

// TestWindowIsStillChecked shows that since and until do not filter the
// owner, but must still be valid.
func TestWindowIsStillChecked(t *testing.T) {
	bad := "/collect?service=checkout&since=2026-12-24T00:00:00Z&until=2026-12-17T00:00:00Z"
	if rec := collect(t, bad, list(checkout), list(teamOne)); rec.Code != http.StatusBadRequest {
		t.Errorf("since after until: status = %d, want 400", rec.Code)
	}
}
