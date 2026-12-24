package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/snow"
)

// The window every test asks about.
const target = "/collect?service=checkout&since=2026-12-17T00:00:00Z&until=2026-12-24T00:00:00Z"

const checkout = `{"sys_id": "s1", "name": "checkout"}`

var fixedNow = time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)

// list returns a handler that answers like ServiceNow with these records.
func list(records ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Total-Count", fmt.Sprint(len(records)))
		_, _ = fmt.Fprintf(w, `{"result": [%s]}`, strings.Join(records, ","))
	}
}

// changeRecord returns a change_request record for the service with this sys_id.
func changeRecord(number, service, start, end string) string {
	return fmt.Sprintf(`{"number": %q, "cmdb_ci": {"link": "x", "value": %q}, "category": "release", "work_start": %q, "work_end": %q}`,
		number, service, start, end)
}

// collect runs the real collector and its HTTP layer against a ServiceNow
// that answers with the given handlers, and returns the collector's response.
func collect(t *testing.T, services, changeRequests http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/now/table/cmdb_ci_service", services)
	mux.HandleFunc("GET /api/now/table/change_request", changeRequests)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client, err := snow.New(srv.URL, 200*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	c := &changes{snow: client, now: func() time.Time { return fixedNow }}
	rec := httptest.NewRecorder()
	collector.NewHandler(c, slog.New(slog.DiscardHandler)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

// decode reads the evidence from a 200 response.
func decode(t *testing.T, rec *httptest.ResponseRecorder) []incident.Evidence {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body)
	}
	var body struct {
		Evidence []incident.Evidence `json:"evidence"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding body: %v", err)
	}
	return body.Evidence
}

func TestWindow(t *testing.T) {
	tests := []struct {
		name       string
		start, end string
		want       bool
	}{
		{"inside", "2026-12-20 10:00:00", "2026-12-20 11:00:00", true},
		{"started before since, finished inside", "2026-12-16 23:00:00", "2026-12-17 01:00:00", true},
		{"still running at until", "2026-12-23 23:00:00", "2026-12-24 01:00:00", true},
		{"covers the whole window", "2026-12-16 00:00:00", "2026-12-25 00:00:00", true},
		{"finished exactly at since", "2026-12-16 23:00:00", "2026-12-17 00:00:00", true},
		{"finished one second before since", "2026-12-16 23:00:00", "2026-12-16 23:59:59", false},
		{"started exactly at until", "2026-12-24 00:00:00", "2026-12-24 01:00:00", true},
		{"unfinished, started inside", "2026-12-23 10:00:00", "", true},
		{"unfinished, started before since", "2026-12-01 10:00:00", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := decode(t, collect(t, list(checkout), list(changeRecord("CHG1", "s1", tt.start, tt.end))))
			if found := len(got) == 1; found != tt.want {
				t.Errorf("change from %q to %q: found = %v, want %v", tt.start, tt.end, found, tt.want)
			}
		})
	}
}

func TestEvidence(t *testing.T) {
	const wantQuery = "cmdb_ci=s1^work_start<=2026-12-24 00:00:00"
	records := list(
		changeRecord("CHG1", "s1", "2026-12-18 10:00:00", "2026-12-18 11:00:00"),
		changeRecord("CHG3", "s1", "2026-12-22 10:00:00", ""),
		changeRecord("CHG2", "s1", "2026-12-20 10:00:00", "2026-12-20 11:00:00"),
	)
	got := decode(t, collect(t, list(checkout), func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query().Get("sysparm_query"); q != wantQuery {
			t.Errorf("sysparm_query = %q, want %q", q, wantQuery)
		}
		records(w, r)
	}))

	var order []string
	for _, e := range got {
		order = append(order, e.Fact.Subject)
	}
	if want := []string{"CHG3", "CHG2", "CHG1"}; !slices.Equal(order, want) {
		t.Fatalf("order = %v, want newest first: %v", order, want)
	}

	// CHG3 has no work_end, so it is still in progress.
	if end := got[0].Fact.End; end != nil {
		t.Errorf("unfinished change has end %v, want null", end)
	}

	e := got[1]
	wantEnd := time.Date(2026, time.December, 20, 11, 0, 0, 0, time.UTC)
	wantFact := incident.Fact{
		Kind:      incident.FactChange,
		ServiceID: "checkout", // the name, not the sys_id "s1"
		Subject:   "CHG2",
		Value:     "release",
		Time:      time.Date(2026, time.December, 20, 10, 0, 0, 0, time.UTC),
		End:       &wantEnd,
	}
	// End is a pointer, so != would compare addresses. DeepEqual compares
	// the times they point to.
	if !reflect.DeepEqual(e.Fact, wantFact) {
		t.Errorf("fact = %+v, want %+v", e.Fact, wantFact)
	}
	if e.ID != "" || e.Collector != "changes" || !e.Observed.Equal(fixedNow) || e.Query != "change_request?sysparm_query="+wantQuery {
		t.Errorf("evidence = %+v, want no ID, collector changes, the fixed time and the query", e)
	}
	if !strings.Contains(string(e.Raw), `"work_end":"2026-12-20 11:00:00"`) {
		t.Errorf("raw = %s, want the source record", e.Raw)
	}
}

// TestEndIsAlwaysSent checks the JSON itself: an unfinished change must say
// "end":null, not leave the field out.
func TestEndIsAlwaysSent(t *testing.T) {
	rec := collect(t, list(checkout), list(changeRecord("CHG1", "s1", "2026-12-23 10:00:00", "")))
	if !strings.Contains(rec.Body.String(), `"end":null`) {
		t.Errorf("body = %s, want it to contain \"end\":null", rec.Body)
	}
}

func TestStatuses(t *testing.T) {
	const start, end = "2026-12-20 10:00:00", "2026-12-20 11:00:00"
	good := changeRecord("CHG1", "s1", start, end)

	// slow waits until the collector gives up.
	slow := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	broken := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Total-Count", "1")
		_, _ = w.Write([]byte(`{"result": [{"number"`))
	}
	failing := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
	missing := http.NotFound
	cutOff := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Total-Count", "9")
		_, _ = fmt.Fprintf(w, `{"result": [%s]}`, good)
	}

	tests := []struct {
		name     string
		services http.HandlerFunc
		changes  http.HandlerFunc
		want     int
		wantBody string
	}{
		{"nothing found", list(checkout), list(), 200, `"evidence":[]`},
		{"unknown service", list(), list(good), 404, "unknown service"},
		{"service filter ignored", list(checkout, `{"sys_id": "s2", "name": "payments"}`), list(good), 502, "ignored the filter"},
		{"service lookup slow", slow, list(good), 504, "deadline"},
		{"service table missing", missing, list(good), 502, "404"},
		{"changes slow", list(checkout), slow, 504, "deadline"},
		{"changes failing", list(checkout), failing, 502, "500"},
		{"broken JSON", list(checkout), broken, 502, "not the JSON"},
		{"cut-off result", list(checkout), cutOff, 502, "not complete"},
		{"change for another service", list(checkout), list(good, changeRecord("CHG2", "s2", start, end)), 502, "CHG2 belongs to another service"},
		{"change after the window", list(checkout), list(good, changeRecord("CHG2", "s1", "2026-12-24 00:00:01", "")), 502, "CHG2 started after"},
		{"change that never started", list(checkout), list(changeRecord("CHG2", "s1", "", "")), 502, "work_start"},
		{"bad work_end", list(checkout), list(changeRecord("CHG2", "s1", start, "soon")), 502, "work_end"},
		{"finished before it started", list(checkout), list(changeRecord("CHG2", "s1", end, start)), 502, "finished before it started"},
		{"no work_end field", list(checkout), list(`{"number": "CHG2", "cmdb_ci": {"value": "s1"}, "work_start": "2026-12-20 10:00:00"}`), 502, "no work_end field"},
		{"empty record", list(checkout), list(`{}`), 502, "no number"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := collect(t, tt.services, tt.changes)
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
