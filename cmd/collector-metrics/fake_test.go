package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/prom"
)

// until is long before today, so a query about the real now would be noticed.
var until = time.Date(2020, time.March, 1, 12, 0, 0, 0, time.UTC)

// none is no value at all, unlike NaN, which is a value.
var none = math.Inf(-1)

// series is one series of the fake Prometheus.
type series struct {
	labels string // such as `"pod":"a","service":"b"`
	// value gives the value for each of the 5-minute steps: 0 is now, 1 is the
	// one before it, and so on.
	value func(step int) float64
}

// always is a value that never changes.
func always(v float64) func(int) float64 { return func(int) float64 { return v } }

// ago is a time as Prometheus sends it, so long before until.
func ago(d time.Duration) float64 { return float64(until.Add(-d).Unix()) }

// fake is a Prometheus that knows the answer to each query by its name.
type fake struct {
	t       *testing.T
	service string // the one the test asks about
	window  time.Duration
	series  map[string][]series
	failing string // the name of a query that fails
	// minute has functions that give the value of every series of a query for each
	// minute: 0 is now. They replace those of the series.
	minute map[string]func(minute int) float64
	// collected returns the series that Prometheus collected for a selector, as
	// JSON. If it is nil, there are none.
	collected func(selector string) string
	asked     atomic.Int32 // how often it was used
}

// at returns a value some minutes before now. If a series only has values for each
// step, this is the older of the two around it.
func (f *fake) at(name string, s series, minute int) float64 {
	if value := f.minute[name]; value != nil {
		return value(minute)
	}
	return s.value((minute + 4) / 5)
}

// newFake returns a Prometheus with a shop where all is well: checkout calls
// payments, and both have one pod that answers.
func newFake(t *testing.T, service string) *fake {
	other := map[string]string{"checkout": "payments", "payments": "checkout"}[service]
	one := func(svc string) string { return fmt.Sprintf(`"service":%q,"pod":"%s-1"`, svc, svc) }
	route := `"method":"POST","route":"/orders"`
	f := &fake{t: t, service: service, window: 24 * time.Hour, series: map[string][]series{
		qUp:           {{one(service), always(1)}, {one(other), always(1)}},
		qScraped:      {{one(service), always(ago(5 * time.Second))}, {one(other), always(ago(9 * time.Second))}},
		qLastSeen:     {{fmt.Sprintf(`"pod":"%s-1"`, service), always(ago(5 * time.Second))}},
		qLastAnswered: {{fmt.Sprintf(`"pod":"%s-1"`, service), always(ago(0))}},
		qCoverage:     {{"", always(20)}},
		qRequests:     {{route, always(0.4)}},
		qErrorShare:   {{route, always(0)}},
		qDuration:     {{route, always(0.02)}},
	}}
	for _, le := range []string{"0.01", "0.025", "0.05", "2", "4", "6", "10", "+Inf"} {
		f.series[qEdges] = append(f.series[qEdges], series{fmt.Sprintf(`"le":%q`, le), always(1)})
	}
	return f
}

// remove makes a service vanish from Prometheus's list of pods.
func (f *fake) remove(service string) {
	for _, q := range []string{qUp, qScraped} {
		var rest []series
		for _, s := range f.series[q] {
			if !strings.Contains(s.labels, `"service":"`+service+`"`) {
				rest = append(rest, s)
			}
		}
		f.series[q] = rest
	}
}

func (f *fake) request() collector.Request {
	return collector.Request{Service: f.service, Since: until.Add(-f.window), Until: until}
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if selector, isCollected := strings.CutSuffix(r.URL.Query().Get("query"), "s]"); isCollected {
		f.asked.Add(1)
		results := ""
		if f.collected != nil {
			results = f.collected(selector[:strings.LastIndex(selector, "[")])
		}
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[%s]}}`, results)
		return
	}
	// The same expression is asked every 5 minutes and every minute.
	step, _ := strconv.Atoi(r.URL.Query().Get("step")) // 0 for a moment
	name := ""
	for n, q := range newQueries(f.request()) {
		if q.expr == r.URL.Query().Get("query") && int(q.step.Seconds()) == step {
			name = n
		}
	}
	if name == "" {
		f.t.Errorf("unexpected query %s", r.URL)
	}
	if name == f.failing {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprint(w, `{"status":"error","errorType":"timeout","error":"query timed out"}`)
		return
	}

	param := func(name string) time.Time {
		t, err := time.Parse(time.RFC3339, r.URL.Query().Get(name))
		if err != nil {
			f.t.Errorf("%s: %v", r.URL, err)
		}
		return t
	}
	sample := func(minute int, value float64) string {
		return fmt.Sprintf(`[%d,"%s"]`, until.Add(-time.Duration(minute)*time.Minute).Unix(), strconv.FormatFloat(value, 'g', -1, 64))
	}
	isRange := strings.HasSuffix(r.URL.Path, "_range")
	perStep := step / 60 // minutes
	name = strings.TrimSuffix(name, byMinute)
	var results []string
	for _, s := range f.series[name] {
		if !isRange {
			if v := f.at(name, s, 0); v != none {
				results = append(results, fmt.Sprintf(`{"metric":{%s},"value":%s}`, s.labels, sample(0, v)))
			}
			continue
		}
		var samples []string
		for minute := int(until.Sub(param("start")).Minutes()); minute >= 0; minute -= perStep {
			if v := f.at(name, s, minute); v != none {
				samples = append(samples, sample(minute, v))
			}
		}
		if len(samples) > 0 {
			results = append(results, fmt.Sprintf(`{"metric":{%s},"values":[%s]}`, s.labels, strings.Join(samples, ",")))
		}
	}
	kind := "vector"
	if isRange {
		kind = "matrix"
	}
	_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":%q,"result":[%s]}}`, kind, strings.Join(results, ","))
}

// collectFrom runs the real collector and its HTTP layer against f. It returns the
// status, the evidence, and the error if there is one.
func collectFrom(t *testing.T, f *fake) (status int, evidence []incident.Evidence, problem string) {
	t.Helper()
	srv := httptest.NewServer(f)
	defer srv.Close()
	client, err := prom.New(srv.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	m := &metrics{prom: client, now: time.Now}
	req := f.request()
	w := httptest.NewRecorder()
	collector.NewHandler(m, slog.New(slog.DiscardHandler)).ServeHTTP(w, httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/collect?service=%s&since=%s&until=%s", req.Service, req.Since.Format(time.RFC3339), req.Until.Format(time.RFC3339)), nil))

	var body struct {
		Evidence []incident.Evidence `json:"evidence"`
		Error    string              `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	for _, e := range body.Evidence {
		if err := e.Fact.Check(); err != nil || e.Collector != "metrics" || e.Fact.ServiceID != f.service || !e.Fact.Time.Equal(until) ||
			!strings.Contains(e.Query, "2020-03-01T12:00:00Z") || len(e.Raw) == 0 {
			t.Errorf("bad evidence: %v: %+v", err, e)
		}
	}
	return w.Code, body.Evidence, body.Error
}

// mustCollect is collectFrom for a case that must work.
func mustCollect(t *testing.T, f *fake) []incident.Evidence {
	t.Helper()
	status, evidence, problem := collectFrom(t, f)
	if status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, problem)
	}
	return evidence
}

// states returns the state facts, such as "checkout-1 answering".
func states(evidence []incident.Evidence) []string {
	var out []string
	for _, e := range evidence {
		if e.Fact.Kind == incident.FactState {
			out = append(out, e.Fact.Subject+" "+e.Fact.Value)
		}
	}
	return out
}
