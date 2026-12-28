package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// defaultLimit is ServiceNow's default for sysparm_limit.
const defaultLimit = 10000

// server answers GET requests shaped like ServiceNow's Table API. It only
// reads: nothing it serves can change the data.
//
// There is no login yet. Anyone who can reach the server can read
// everything in it, which is fine for made-up data on a local machine.
type server struct {
	tables       map[string]*table
	extraChanges string // file with extra changes, read on each request; "" if there is none
	log          *slog.Logger
}

// routes returns the handler for every path fakesnow serves.
//
// The two table routes accept any method, so that the handlers can answer
// methods other than GET with a 405 in ServiceNow's error shape.
func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/now/table/{table}", s.handleList)
	mux.HandleFunc("/api/now/table/{table}/{sys_id}", s.handleRecord)
	mux.HandleFunc("GET /healthz", handleHealth)
	return mux
}

// handleList serves GET /api/now/table/{table}.
func (s *server) handleList(w http.ResponseWriter, r *http.Request) {
	if !s.allowGET(w, r) {
		return
	}
	tbl, ok := s.table(w, r)
	if !ok {
		return
	}

	query := r.URL.Query()
	if err := checkParams(query, "sysparm_query", "sysparm_fields", "sysparm_limit"); err != nil {
		s.badRequest(w, err)
		return
	}
	conds, err := parseQuery(query.Get("sysparm_query"), tbl)
	if err != nil {
		s.badRequest(w, err)
		return
	}
	fields, err := parseFields(query.Get("sysparm_fields"), tbl.fields)
	if err != nil {
		s.badRequest(w, err)
		return
	}
	limit, err := parseLimit(query.Get("sysparm_limit"))
	if err != nil {
		s.badRequest(w, err)
		return
	}

	// Real ServiceNow sends an empty array, not null, when nothing matches.
	result := []map[string]any{}
	total := 0
	for _, rec := range tbl.records {
		if !matchesAll(rec, conds) {
			continue
		}
		total++
		if len(result) < limit {
			result = append(result, render(r, tbl, rec, fields))
		}
	}

	// X-Total-Count counts every match, even past the limit.
	w.Header().Set("X-Total-Count", strconv.Itoa(total))
	s.writeJSON(w, http.StatusOK, map[string]any{"result": result})
}

// handleRecord serves GET /api/now/table/{table}/{sys_id}.
func (s *server) handleRecord(w http.ResponseWriter, r *http.Request) {
	if !s.allowGET(w, r) {
		return
	}
	tbl, ok := s.table(w, r)
	if !ok {
		return
	}

	query := r.URL.Query()
	if err := checkParams(query, "sysparm_fields"); err != nil {
		s.badRequest(w, err)
		return
	}
	fields, err := parseFields(query.Get("sysparm_fields"), tbl.fields)
	if err != nil {
		s.badRequest(w, err)
		return
	}

	id := r.PathValue("sys_id")
	for _, rec := range tbl.records {
		if rec["sys_id"] == id {
			s.writeJSON(w, http.StatusOK, map[string]any{"result": render(r, tbl, rec, fields)})
			return
		}
	}
	s.writeError(w, http.StatusNotFound, "No Record found", "Record doesn't exist or ACL restricts the record retrieval")
}

// handleHealth tells Kubernetes the server is up.
func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintln(w, "ok") // nothing useful to do if the client has gone
}

// allowGET answers any method other than GET with a 405 and returns false.
func (s *server) allowGET(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet {
		return true
	}
	w.Header().Set("Allow", http.MethodGet)
	s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed",
		fmt.Sprintf("%s is not supported; fakesnow is read-only and supports only GET", r.Method))
	return false
}

// table looks up the table named in the path. If there is none, it writes a
// 404 and returns false. Changes include the extra ones; if those cannot be
// read, it writes a 500 and returns false.
func (s *server) table(w http.ResponseWriter, r *http.Request) (*table, bool) {
	name := r.PathValue("table")
	tbl, ok := s.tables[name]
	if !ok {
		s.writeError(w, http.StatusNotFound, "Invalid table "+name, "fakesnow has no table called "+strconv.Quote(name))
		return nil, false
	}
	if name == "change_request" {
		var err error
		if tbl, err = s.changesWithExtra(); err != nil {
			s.log.Error("cannot read the changes", "error", err)
			s.writeError(w, http.StatusInternalServerError, "Cannot read the changes", err.Error())
			return nil, false
		}
	}
	return tbl, true
}

// checkParams fails if the URL has a parameter not in allowed, or gives a
// parameter more than once. Real ServiceNow ignores parameters it does not
// know; fakesnow refuses, so a typo cannot quietly change the answer.
func checkParams(query url.Values, allowed ...string) error {
	for name, values := range query {
		if !slices.Contains(allowed, name) {
			return fmt.Errorf("unsupported parameter %q; this endpoint supports only %s", name, strings.Join(allowed, ", "))
		}
		if len(values) > 1 {
			return fmt.Errorf("parameter %q is given %d times; give it once", name, len(values))
		}
	}
	return nil
}

// parseFields reads sysparm_fields, a comma-separated list of field names.
// An empty value means every field.
func parseFields(value string, known []string) ([]string, error) {
	if value == "" {
		return known, nil
	}
	var fields []string
	for _, f := range strings.Split(value, ",") {
		f = strings.TrimSpace(f)
		if !slices.Contains(known, f) {
			return nil, fmt.Errorf("unknown field %q in sysparm_fields", f)
		}
		fields = append(fields, f)
	}
	return fields, nil
}

// parseLimit reads sysparm_limit, which must be a whole number of at least 1.
func parseLimit(value string) (int, error) {
	if value == "" {
		return defaultLimit, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("sysparm_limit must be a whole number of at least 1, not %q", value)
	}
	return n, nil
}

// matchesAll reports whether rec satisfies every condition.
func matchesAll(rec record, conds []condition) bool {
	for _, c := range conds {
		if !c.matches(rec[c.field]) {
			return false
		}
	}
	return true
}

// reference is how ServiceNow shows a field that points to another record.
type reference struct {
	Link  string `json:"link"`
	Value string `json:"value"` // the sys_id of the record pointed to
}

// render picks the requested fields of rec, ready to encode as JSON.
// Reference fields become a reference; an empty one stays an empty string,
// as in ServiceNow.
func render(r *http.Request, tbl *table, rec record, fields []string) map[string]any {
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		value := rec[f]
		target, isRef := tbl.refs[f]
		if isRef && value != "" {
			out[f] = reference{Link: baseURL(r) + "/api/now/table/" + target + "/" + value, Value: value}
		} else {
			out[f] = value
		}
	}
	return out
}

// baseURL is the scheme and host the client used to reach us, so links in
// the response point back to this server.
func baseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// errorResponse is ServiceNow's shape for an error.
type errorResponse struct {
	Error struct {
		Message string `json:"message"`
		Detail  string `json:"detail"`
	} `json:"error"`
	Status string `json:"status"`
}

func (s *server) badRequest(w http.ResponseWriter, err error) {
	s.writeError(w, http.StatusBadRequest, "Invalid request", err.Error())
}

func (s *server) writeError(w http.ResponseWriter, status int, message, detail string) {
	var body errorResponse
	body.Error.Message = message
	body.Error.Detail = detail
	body.Status = "failure"
	s.writeJSON(w, status, body)
}

func (s *server) writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	// By default Go writes < and > as \u003c and \u003e, to be safe inside
	// HTML. This is an API, so keep them readable.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(body); err != nil {
		// The status is already sent, so all we can do is log it.
		s.log.Warn("writing response", "error", err)
	}
}
