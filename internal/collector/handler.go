package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// NewHandler returns the HTTP handler for c. It serves:
//
//	GET /collect?service=checkout&since=<RFC 3339>&until=<RFC 3339>
//	GET /healthz
func NewHandler(c Collector, log *slog.Logger) http.Handler {
	h := &handler{collector: c, log: log}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /collect", h.handleCollect)
	mux.HandleFunc("GET /healthz", handleHealth)
	return mux
}

type handler struct {
	collector Collector
	log       *slog.Logger
}

// response is the body of a 200.
type response struct {
	Collector string              `json:"collector"`
	Evidence  []incident.Evidence `json:"evidence"`
}

// errorResponse is the body of every error. It has no "evidence" field, so it
// cannot be mistaken for an empty answer.
type errorResponse struct {
	Collector string `json:"collector"`
	Error     string `json:"error"`
}

// handleCollect serves GET /collect.
func (h *handler) handleCollect(w http.ResponseWriter, r *http.Request) {
	req, err := parseRequest(r.URL.RawQuery)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	evidence, err := h.collector.Collect(r.Context(), req)
	switch {
	case errors.Is(err, ErrUnknownService):
		h.writeError(w, http.StatusNotFound, fmt.Sprintf("unknown service %q", req.Service))
		return
	case errors.Is(err, context.DeadlineExceeded):
		h.fail(w, http.StatusGatewayTimeout, req, err)
		return
	case err != nil:
		h.fail(w, http.StatusBadGateway, req, err)
		return
	}

	// A nil slice would be sent as null. "Found nothing" must be [].
	if evidence == nil {
		evidence = []incident.Evidence{}
	}
	h.writeJSON(w, http.StatusOK, response{Collector: h.collector.Name(), Evidence: evidence})
}

// handleHealth says this program is up. It does not call the source: if
// ServiceNow is down, restarting the collector would not help.
func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintln(w, "ok") // nothing useful to do if the client has gone
}

// serviceName matches the names we accept. Collectors put the name into
// queries for other systems, so characters with a special meaning there, such
// as ^ or a quote, are refused here for all of them.
var serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// parseRequest reads and checks the parameters of /collect.
func parseRequest(rawQuery string) (Request, error) {
	// r.URL.Query() quietly drops parts it cannot parse; ParseQuery reports them.
	params, err := url.ParseQuery(rawQuery)
	if err != nil {
		return Request{}, fmt.Errorf("bad query string: %w", err)
	}
	for name := range params {
		if name != "service" && name != "since" && name != "until" {
			return Request{}, fmt.Errorf("unsupported parameter %q; use service, since and until", name)
		}
	}

	service, err := one(params, "service")
	if err != nil {
		return Request{}, err
	}
	if !serviceName.MatchString(service) {
		return Request{}, fmt.Errorf("service %q is not a valid name; use letters, digits, dots, dashes and underscores", service)
	}
	since, err := timeParam(params, "since")
	if err != nil {
		return Request{}, err
	}
	until, err := timeParam(params, "until")
	if err != nil {
		return Request{}, err
	}
	if since.After(until) {
		return Request{}, errors.New("since must not be after until")
	}
	return Request{Service: service, Since: since, Until: until}, nil
}

// one returns the value of a parameter that must be given exactly once.
func one(params url.Values, name string) (string, error) {
	values := params[name]
	if len(values) > 1 {
		return "", fmt.Errorf("parameter %q is given %d times; give it once", name, len(values))
	}
	if len(values) == 0 || values[0] == "" {
		return "", fmt.Errorf("parameter %q is missing", name)
	}
	return values[0], nil
}

// timeParam returns the value of a parameter that must be an RFC 3339 time.
func timeParam(params url.Values, name string) (time.Time, error) {
	value, err := one(params, name)
	if err != nil {
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s must be an RFC 3339 time such as 2026-12-17T00:00:00Z (write + as %%2B in a URL), not %q", name, value)
	}
	return t, nil
}

// fail logs a failure to collect and reports it to the caller.
func (h *handler) fail(w http.ResponseWriter, status int, req Request, err error) {
	h.log.Warn("could not collect", "service", req.Service, "status", status, "error", err)
	h.writeError(w, status, err.Error())
}

func (h *handler) writeError(w http.ResponseWriter, status int, message string) {
	h.writeJSON(w, status, errorResponse{Collector: h.collector.Name(), Error: message})
}

func (h *handler) writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false) // keep < and > readable in queries
	if err := enc.Encode(body); err != nil {
		// The status is already sent, so all we can do is log it.
		h.log.Warn("writing response", "error", err)
	}
}
