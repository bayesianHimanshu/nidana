package collect

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

var testRequest = Request{
	Service: "checkout",
	Since:   time.Date(2026, time.December, 17, 0, 0, 0, 0, time.UTC),
	Until:   time.Date(2026, time.December, 24, 0, 0, 0, 0, time.UTC),
}

// safetyTimeout only stops a broken test from hanging. No test that passes
// waits for it.
const safetyTimeout = 10 * time.Second

// newClient starts a server that runs handler and returns a client for it.
func newClient(t *testing.T, name string, timeout time.Duration, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := NewClient(name, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.timeout = timeout
	return c
}

// reply returns a handler that always sends the same response.
func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

// found returns a handler for a collector that found one owner fact for each subject.
func found(collector string, subjects ...string) http.HandlerFunc {
	var items []string
	for _, s := range subjects {
		items = append(items, fact(collector, "checkout", "owner", s))
	}
	return reply(200, fmt.Sprintf(`{"collector": %q, "evidence": [%s]}`, collector, strings.Join(items, ",")))
}

// fact returns one piece of evidence as JSON. It has no "end" field.
func fact(collector, service, kind, subject string) string {
	return fmt.Sprintf(`{"collector": %q, "fact": {"kind": %q, "service_id": %q, "subject": %q}}`, collector, kind, service, subject)
}

// unknown returns a handler for a collector that does not know the service.
func unknown(collector string) http.HandlerFunc {
	return reply(404, fmt.Sprintf(`{"collector": %q, "error": "unknown service"}`, collector))
}

// slow never answers. It waits until the client gives up.
func slow(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

func subjects(evidence []incident.Evidence) []string {
	var out []string
	for _, e := range evidence {
		out = append(out, e.Fact.Subject)
	}
	return out
}

// TestAllCallsAtTheSameTime proves the calls overlap. Each server holds its
// answer until every server has been called. If the calls were made one after
// another, the first would never be answered.
func TestAllCallsAtTheSameTime(t *testing.T) {
	names := []string{"a", "b", "c"}
	var called sync.WaitGroup
	called.Add(len(names))

	var clients []*Client
	for _, name := range names {
		clients = append(clients, newClient(t, name, safetyTimeout, func(w http.ResponseWriter, r *http.Request) {
			called.Done()
			everyone := make(chan struct{})
			go func() { called.Wait(); close(everyone) }()
			select {
			case <-everyone:
				found(name, name)(w, r)
			case <-r.Context().Done(): // the client gave up, so the test fails
			}
		}))
	}

	got, err := All(t.Context(), clients, testRequest)
	if err != nil || got.Answered != 3 || len(got.Gaps) != 0 {
		t.Errorf("All = %+v, %v; want three answers and no gaps", got, err)
	}
}

// TestAllOrderIsStable makes the collectors answer in one order and then the
// other, and expects the same evidence order both times.
func TestAllOrderIsStable(t *testing.T) {
	for _, first := range []string{"a", "b"} {
		t.Run(first+" answers first", func(t *testing.T) {
			firstDone := make(chan struct{})
			handler := func(name string, h http.HandlerFunc) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					if name == first {
						h(w, r)
						close(firstDone)
						return
					}
					select {
					case <-firstDone:
						h(w, r)
					case <-r.Context().Done():
					}
				}
			}
			clients := []*Client{
				newClient(t, "a", safetyTimeout, handler("a", found("a", "a1", "a2"))),
				newClient(t, "b", safetyTimeout, handler("b", found("b", "b1"))),
			}
			got, err := All(t.Context(), clients, testRequest)
			if err != nil {
				t.Fatal(err)
			}
			if order, want := subjects(got.Evidence), []string{"a1", "a2", "b1"}; !slices.Equal(order, want) {
				t.Errorf("order = %v, want %v", order, want)
			}
		})
	}
}

func TestAllOutcomes(t *testing.T) {
	const noPod = `{"kind": "log", "service_id": "checkout", "value": "no pod", "time": "2026-12-24T00:00:01Z", "log": {}}`
	failing := func(name string) http.HandlerFunc {
		return reply(502, fmt.Sprintf(`{"collector": %q, "error": "ServiceNow is down"}`, name))
	}
	tests := []struct {
		name         string
		a, b         http.HandlerFunc
		wantSubjects []string
		wantAnswered int
		wantGaps     []string // "collector: a piece of the reason"
		wantErr      error
	}{
		{"both answer", found("a", "a1"), found("b", "b1"), []string{"a1", "b1"}, 2, nil, nil},
		{"both find nothing", found("a"), found("b"), nil, 2, nil, nil},
		{"one is slow", slow, found("b", "b1"), []string{"b1"}, 1, []string{"a: did not answer within"}, nil},
		{"one fails", failing("a"), found("b", "b1"), []string{"b1"}, 1, []string{"a: 502 Bad Gateway: ServiceNow is down"}, nil},
		{"all fail", failing("a"), slow, nil, 0, []string{"a: ServiceNow is down", "b: did not answer within"}, nil},
		{
			"one lies about the service",
			reply(200, `{"collector": "a", "evidence": [`+fact("a", "payments", "owner", "x")+`]}`), found("b", "b1"),
			[]string{"b1"}, 1, []string{`a: about service "payments", not "checkout"`}, nil,
		},
		{"both say unknown", unknown("a"), unknown("b"), nil, 0, nil, ErrUnknownService},
		{"one says unknown, one fails", unknown("a"), failing("b"), nil, 0, []string{"b: ServiceNow is down"}, ErrUnknownService},
		{"they disagree", unknown("a"), found("b", "b1"), []string{"b1"}, 1, []string{"a: another collector does"}, nil},
		{"no pod is no sign of a service", evidence(noPod), unknown("b"), []string{""}, 1, nil, ErrUnknownService},
		{"no pod, but another collector knows it", evidence(noPod), found("b", "b1"), []string{"", "b1"}, 2, nil, nil},
		{"no pod, and nobody else can tell", evidence(noPod), failing("b"), []string{""}, 1, []string{"b: ServiceNow is down"}, nil},
		{"they disagree, nothing found", unknown("a"), found("b"), nil, 1, []string{"a: another collector does"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A slow server never answers, so a short timeout only makes the
			// test quicker. The other servers answer at once.
			client := func(name string, h http.HandlerFunc) *Client {
				c := newClient(t, name, safetyTimeout, h)
				if strings.Contains(strings.Join(tt.wantGaps, " "), name+": did not answer") {
					c.timeout = 50 * time.Millisecond
				}
				return c
			}
			got, err := All(t.Context(), []*Client{client("a", tt.a), client("b", tt.b)}, testRequest)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}
			if s := subjects(got.Evidence); !slices.Equal(s, tt.wantSubjects) {
				t.Errorf("evidence = %v, want %v", s, tt.wantSubjects)
			}
			if got.Answered != tt.wantAnswered {
				t.Errorf("answered = %d, want %d", got.Answered, tt.wantAnswered)
			}
			if len(got.Gaps) != len(tt.wantGaps) {
				t.Fatalf("gaps = %+v, want %v", got.Gaps, tt.wantGaps)
			}
			for i, want := range tt.wantGaps {
				name, reason, _ := strings.Cut(want, ": ")
				if g := got.Gaps[i]; g.Collector != name || !strings.Contains(g.Reason, reason) {
					t.Errorf("gap = %+v, want %s", g, want)
				}
			}
		})
	}
}

func TestAllStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c := newClient(t, "a", safetyTimeout, func(w http.ResponseWriter, r *http.Request) {
		cancel() // like Ctrl+C while the collector is working
		slow(w, r)
	})
	got, err := All(ctx, []*Client{c}, testRequest)
	if err != nil || len(got.Gaps) != 1 || !strings.Contains(got.Gaps[0].Reason, "stopped before it answered") {
		t.Errorf("All = %+v, %v; want one gap saying the run was stopped", got, err)
	}
}

func TestCollectSendsRequest(t *testing.T) {
	c := newClient(t, "a", safetyTimeout, func(w http.ResponseWriter, r *http.Request) {
		want := "/collect?service=checkout&since=2026-12-17T00%3A00%3A00Z&until=2026-12-24T00%3A00%3A00Z"
		if r.Method != http.MethodGet || r.URL.String() != want {
			t.Errorf("request = %s %s, want GET %s", r.Method, r.URL, want)
		}
		found("a")(w, r)
	})
	if _, err := c.Collect(t.Context(), testRequest); err != nil {
		t.Error(err)
	}
}

func TestCollectDistrustsBadAnswers(t *testing.T) {
	change := fact("a", "checkout", "change", "CHG1") // has no "end"

	tests := []struct {
		name    string
		handler http.HandlerFunc
		wantErr string
	}{
		{"broken JSON", reply(200, `{"collector": "a", "evid`), "not the JSON we expect"},
		{"another collector's name", found("b", "x"), `calls itself "b"`},
		{"no evidence list", reply(200, `{"collector": "a"}`), `no "evidence" list`},
		{"null evidence list", reply(200, `{"collector": "a", "evidence": null}`), `no "evidence" list`},
		{"evidence from another collector", reply(200, `{"collector": "a", "evidence": [`+fact("b", "checkout", "owner", "x")+`]}`), `from collector "b"`},
		{"one good, one bad", reply(200, `{"collector": "a", "evidence": [`+fact("a", "checkout", "owner", "x")+`, null]}`), "evidence 2 of 2"},
		{"unknown kind", reply(200, `{"collector": "a", "evidence": [`+fact("a", "checkout", "rumour", "x")+`]}`), `unknown kind of fact "rumour"`},
		{"change with no end field", reply(200, `{"collector": "a", "evidence": [`+change+`]}`), `no "end" field`},
		{"too big", reply(200, `{"collector": "a", "evidence": []}`+strings.Repeat(" ", MaxBody)), "bigger than"},
		{"404 from something else", reply(404, "404 page not found"), "is the URL right?"},
		{"404 from another collector", unknown("b"), "is the URL right?"},
		{"error page", reply(500, "<html>"), "500 Internal Server Error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newClient(t, "a", safetyTimeout, tt.handler).Collect(t.Context(), testRequest)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Collect = %v, error %v; want an error containing %q", got, err, tt.wantErr)
			}
			if errors.Is(err, ErrUnknownService) {
				t.Errorf("error %v counts as an unknown service, but should not", err)
			}
		})
	}
}

func TestCollectReadsEnd(t *testing.T) {
	body := `{"collector": "a", "evidence": [
		{"collector": "a", "fact": {"kind": "change", "service_id": "checkout", "subject": "CHG2", "end": null}},
		{"collector": "a", "fact": {"kind": "change", "service_id": "checkout", "subject": "CHG1", "end": "2026-12-20T11:00:00Z"}}]}`
	got, err := newClient(t, "a", safetyTimeout, reply(200, body)).Collect(t.Context(), testRequest)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Fact.End != nil {
		t.Errorf("end = %v, want nil for a change in progress", got[0].Fact.End)
	}
	want := time.Date(2026, time.December, 20, 11, 0, 0, 0, time.UTC)
	if end := got[1].Fact.End; end == nil || !end.Equal(want) {
		t.Errorf("end = %v, want %v", end, want)
	}
}

// evidence wraps one fact, as JSON, in an answer from collector a.
func evidence(fact string) http.HandlerFunc {
	return reply(200, `{"collector": "a", "evidence": [{"collector": "a", "query": "q", "raw": {}, "fact": `+fact+`}]}`)
}

func TestCollectReadsStateAndMetric(t *testing.T) {
	state := `{"kind": "state", "service_id": "checkout", "subject": "checkout-1", "value": "not answering",
		"state": {"last_seen": "2026-12-23T23:59:00Z", "last_answered": null}}`
	metric := `{"kind": "metric", "service_id": "checkout", "subject": "p95_duration", "metric": {
		"of": {"method": "POST", "route": "/orders"}, "unit": "seconds", "now": {"from": 10, "to": null}, "missing": "",
		"usual": null, "earlier": 5, "requests": 20}}`
	message := `{"kind": "log", "service_id": "checkout", "subject": "checkout-1", "value": "message",
		"time": "2026-12-23T23:30:00Z", "end": "2026-12-23T23:40:00Z", "log": {
		"covers": {"from": "2026-12-23T23:00:00Z", "to": "2026-12-24T00:00:00Z", "start": "asked", "end": "asked"},
		"message": {"level": "warn", "text": "not saved", "count": 2}}}`
	for _, fact := range []string{state, metric, message} {
		got, err := newClient(t, "a", safetyTimeout, evidence(fact)).Collect(t.Context(), testRequest)
		if err != nil || len(got) != 1 {
			t.Errorf("got %v, %v; want one piece of evidence for %s", got, err, fact)
		}
	}

	bad := map[string]string{
		"a contradiction":              strings.Replace(metric, `"missing": ""`, `"missing": "silent"`, 1),
		"an unknown number":            strings.Replace(metric, "p95_duration", "luck", 1),
		"no upper edge":                strings.Replace(metric, `, "to": null`, ``, 1),
		"no metric":                    `{"kind": "metric", "service_id": "checkout", "subject": "p95_duration"}`,
		"a message without a count":    strings.Replace(message, `"count": 2`, `"count": 0`, 1),
		"a message without its period": strings.Replace(message, `"covers"`, `"other"`, 1),
		"an owner with a state":        strings.Replace(state, `"kind": "state"`, `"kind": "owner"`, 1),
	}
	for name, fact := range bad {
		if _, err := newClient(t, "a", safetyTimeout, evidence(fact)).Collect(t.Context(), testRequest); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	noRaw := reply(200, `{"collector": "a", "evidence": [{"collector": "a", "query": "q", "fact": `+state+`}]}`)
	if _, err := newClient(t, "a", safetyTimeout, noRaw).Collect(t.Context(), testRequest); err == nil {
		t.Error("evidence without raw was accepted")
	}
}

func TestCollectUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing listens at this address any more
	c, err := NewClient("a", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Collect(t.Context(), testRequest); err == nil || !strings.Contains(err.Error(), "could not reach it") {
		t.Errorf("error = %v, want one saying it could not be reached", err)
	}
}

func TestNewClientRejects(t *testing.T) {
	for _, tt := range [][2]string{{"", "http://host"}, {"a", ""}, {"a", "127.0.0.1:8081"}, {"a", "ftp://host"}} {
		if _, err := NewClient(tt[0], tt[1]); err == nil {
			t.Errorf("NewClient(%q, %q) returned no error, want one", tt[0], tt[1])
		}
	}
}
