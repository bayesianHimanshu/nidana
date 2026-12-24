package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// newTestServer returns fakesnow's handler with the embedded data, loaded
// at the fixed test clock.
func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	tables, err := load(seedJSON, fixedNow)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	s := &server{tables: tables, log: slog.New(slog.DiscardHandler)}
	return s.routes()
}

// get sends one request to h and returns the response.
func get(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

// listResponse and recordResponse match the JSON fakesnow sends.
type listResponse struct {
	Result []map[string]any `json:"result"`
}

type recordResponse struct {
	Result map[string]any `json:"result"`
}

// q builds a query string, escaping the values.
func q(pairs ...string) string {
	v := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		v.Set(pairs[i], pairs[i+1])
	}
	return "?" + v.Encode()
}

var (
	checkoutID = sysID("cmdb_ci_service", "checkout")
	sevenDays  = fixedNow.Add(-7 * 24 * time.Hour).Format(snowTime)
)

func TestListEndpoint(t *testing.T) {
	h := newTestServer(t)

	tests := []struct {
		name      string
		target    string
		wantCount int // records in "result"
		wantTotal string
	}{
		{"all services", "/api/now/table/cmdb_ci_service", 6, "6"},
		{"all teams", "/api/now/table/sys_user_group", 4, "4"},
		{"no incidents yet", "/api/now/table/incident", 0, "0"},
		{"limit", "/api/now/table/change_request" + q("sysparm_limit", "3"), 3, "16"},
		{"equals", "/api/now/table/change_request" + q("sysparm_query", "cmdb_ci="+checkoutID), 3, "3"},
		{
			// One checkout change was planned 170h ago but started 3h late,
			// so it is inside the last 7 days by work_start...
			"checkout by actual start",
			"/api/now/table/change_request" + q("sysparm_query", "cmdb_ci="+checkoutID+"^work_start>="+sevenDays),
			2, "2",
		},
		{
			// ...but not by its planned start.
			"checkout by planned start",
			"/api/now/table/change_request" + q("sysparm_query", "cmdb_ci="+checkoutID+"^start_date>="+sevenDays),
			1, "1",
		},
		{"nothing matches", "/api/now/table/change_request" + q("sysparm_query", "number=CHG9999999"), 0, "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(t, h, http.MethodGet, tt.target)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}
			if got := rec.Header().Get("X-Total-Count"); got != tt.wantTotal {
				t.Errorf("X-Total-Count = %q, want %q", got, tt.wantTotal)
			}
			// An empty result must be [], never null.
			if tt.wantCount == 0 && !strings.Contains(rec.Body.String(), `"result":[]`) {
				t.Errorf("empty result is not []: %s", rec.Body)
			}
			var body listResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decoding body: %v", err)
			}
			if len(body.Result) != tt.wantCount {
				t.Errorf("got %d records, want %d", len(body.Result), tt.wantCount)
			}
		})
	}
}

func TestRecordEndpoint(t *testing.T) {
	h := newTestServer(t)

	rec := get(t, h, http.MethodGet, "/api/now/table/cmdb_ci_service/"+checkoutID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body)
	}
	var body recordResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding body: %v", err)
	}
	if body.Result["name"] != "checkout" {
		t.Errorf("name = %v, want checkout", body.Result["name"])
	}
	if body.Result["busines_criticality"] != "1 - most critical" {
		t.Errorf("busines_criticality = %v, want 1 - most critical", body.Result["busines_criticality"])
	}

	// support_group is a reference: {"link": ..., "value": sys_id}.
	teamID := sysID("sys_user_group", "checkout")
	want := map[string]any{
		"link":  "http://example.com/api/now/table/sys_user_group/" + teamID,
		"value": teamID,
	}
	group, ok := body.Result["support_group"].(map[string]any)
	if !ok || group["link"] != want["link"] || group["value"] != want["value"] {
		t.Errorf("support_group = %v, want %v", body.Result["support_group"], want)
	}
}

func TestFieldsParameter(t *testing.T) {
	h := newTestServer(t)

	rec := get(t, h, http.MethodGet, "/api/now/table/change_request"+q("sysparm_fields", "number, work_start", "sysparm_limit", "1"))
	var body listResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding body: %v; body: %s", err, rec.Body)
	}
	if len(body.Result) != 1 {
		t.Fatalf("got %d records, want 1", len(body.Result))
	}
	got := body.Result[0]
	if len(got) != 2 || got["number"] != "CHG0030001" || got["work_start"] == nil {
		t.Errorf("record = %v, want only number CHG0030001 and work_start", got)
	}
}

func TestErrors(t *testing.T) {
	h := newTestServer(t)

	tests := []struct {
		name       string
		method     string
		target     string
		wantStatus int
		wantDetail string // a piece of error.detail
	}{
		{"unknown table", "GET", "/api/now/table/cmdb_ci_server", 404, `no table called "cmdb_ci_server"`},
		{"unknown record", "GET", "/api/now/table/incident/0123456789abcdef0123456789abcdef", 404, "Record doesn't exist"},
		{"unknown table, single record", "GET", "/api/now/table/nope/" + checkoutID, 404, `no table called "nope"`},
		{"POST", "POST", "/api/now/table/incident", 405, "supports only GET"},
		{"DELETE", "DELETE", "/api/now/table/cmdb_ci_service/" + checkoutID, 405, "supports only GET"},
		{"unsupported operator", "GET", "/api/now/table/incident" + q("sysparm_query", "number!=x"), 400, "unsupported query part"},
		{"unknown query field", "GET", "/api/now/table/incident" + q("sysparm_query", "state=1"), 400, `unknown field "state"`},
		{"bad date in query", "GET", "/api/now/table/change_request" + q("sysparm_query", "work_start>=yesterday"), 400, "work_start is a date field"},
		{"bad date for an incident", "GET", "/api/now/table/incident" + q("sysparm_query", "opened_at>=yesterday"), 400, "opened_at is a date field"},
		{"unknown fields entry", "GET", "/api/now/table/incident" + q("sysparm_fields", "number,priority"), 400, `unknown field "priority"`},
		{"limit not a number", "GET", "/api/now/table/incident" + q("sysparm_limit", "ten"), 400, "sysparm_limit"},
		{"limit zero", "GET", "/api/now/table/incident" + q("sysparm_limit", "0"), 400, "sysparm_limit"},
		{"unsupported parameter", "GET", "/api/now/table/incident" + q("sysparm_offset", "10"), 400, `unsupported parameter "sysparm_offset"`},
		{"parameter twice", "GET", "/api/now/table/incident?sysparm_limit=1&sysparm_limit=2", 400, "given 2 times"},
		{"query on single record", "GET", "/api/now/table/cmdb_ci_service/" + checkoutID + q("sysparm_query", "name=x"), 400, "unsupported parameter"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(t, h, tt.method, tt.target)
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			var body errorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decoding body: %v; body: %s", err, rec.Body)
			}
			if body.Status != "failure" || body.Error.Message == "" {
				t.Errorf("body is not in ServiceNow's error shape: %s", rec.Body)
			}
			if !strings.Contains(body.Error.Detail, tt.wantDetail) {
				t.Errorf("detail = %q, want it to contain %q", body.Error.Detail, tt.wantDetail)
			}
			if strings.Contains(rec.Body.String(), `\u003`) {
				t.Errorf("body escapes < or >, which makes it hard to read: %s", rec.Body)
			}
			if tt.wantStatus == http.StatusMethodNotAllowed && rec.Header().Get("Allow") != "GET" {
				t.Errorf("Allow header = %q, want GET", rec.Header().Get("Allow"))
			}
		})
	}
}

func TestHealth(t *testing.T) {
	rec := get(t, newTestServer(t), http.MethodGet, "/healthz")
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Errorf("GET /healthz = %d %q, want 200 \"ok\\n\"", rec.Code, rec.Body)
	}
}
