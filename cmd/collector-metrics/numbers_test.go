package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/prom"
)

// only returns the metric facts with this name.
func only(evidence []incident.Evidence, name string) []incident.Evidence {
	var out []incident.Evidence
	for _, e := range evidence {
		if e.Fact.Kind == incident.FactMetric && e.Fact.Subject == name {
			out = append(out, e)
		}
	}
	return out
}

// one returns the only metric fact with this name.
func one(t *testing.T, evidence []incident.Evidence, name string) *incident.Metric {
	t.Helper()
	found := only(evidence, name)
	if len(found) != 1 {
		t.Fatalf("%d facts for %s, want 1", len(found), name)
	}
	return found[0].Fact.Metric
}

// nowAndBefore is one value now and another one in all earlier steps.
func nowAndBefore(now, before float64) func(int) float64 {
	return func(step int) float64 {
		if step == 0 {
			return now
		}
		return before
	}
}

// text writes a range such as "2-4", "0.4" or "10+".
func text(r *incident.Range) string {
	switch {
	case r == nil:
		return "null"
	case r.To == nil:
		return fmt.Sprintf("%v+", r.From)
	case *r.To == r.From:
		return fmt.Sprint(r.From)
	}
	return fmt.Sprintf("%v-%v", r.From, *r.To)
}

func usualText(u *incident.Usual) string {
	if u == nil {
		return "null"
	}
	return text(&u.Median) + " " + text(&u.Lowest) + " " + text(&u.Highest)
}

func TestNowAndUsual(t *testing.T) {
	const day = 24 * time.Hour
	tests := []struct {
		name    string
		window  time.Duration
		value   func(int) float64
		now     string
		usual   string // median, lowest, highest
		earlier int
	}{
		{"the same all day", day, always(0.4), "0.4", "0.4 0.4 0.4", 287},
		{"now is not in usual", day, nowAndBefore(9, 0.4), "9", "0.4 0.4 0.4", 287},
		{"a real 0", day, nowAndBefore(0, 0.4), "0", "0.4 0.4 0.4", 287},
		{"odd number of values", 40 * time.Minute, func(step int) float64 { return float64(step) }, "0", "4 1 7", 7},
		{"even number: the lower of the middle two", 35 * time.Minute, func(step int) float64 { return float64(step) }, "0", "3 1 6", 6},
		{"one value too few", 30 * time.Minute, always(0.4), "0.4", "null", 5},
		{"no window", 0, always(0.4), "0.4", "null", 0},
		{"no value now", day, nowAndBefore(none, 0.4), "null", "0.4 0.4 0.4", 287},
		{"started 10 minutes ago", day, func(step int) float64 {
			if step > 2 {
				return none
			}
			return 0.4
		}, "0.4", "null", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, "checkout")
			f.window = tt.window
			f.series[qRequests][0].value = tt.value
			f.series[qDuration] = nil
			m := one(t, mustCollect(t, f), incident.MetricRequests)
			if text(m.Now) != tt.now || usualText(m.Usual) != tt.usual || m.Earlier != tt.earlier {
				t.Errorf("now %s, usual %s of %d; want %s, %s of %d", text(m.Now), usualText(m.Usual), m.Earlier, tt.now, tt.usual, tt.earlier)
			}
			if wantMissing := tt.now == "null"; wantMissing != (m.Missing == incident.NoData) {
				t.Errorf("missing = %q", m.Missing)
			}
		})
	}
}

func TestFractionsOfASecond(t *testing.T) {
	f := newFake(t, "checkout")
	srv := httptest.NewServer(f)
	defer srv.Close()
	client, err := prom.New(srv.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	req := f.request()
	req.Until = req.Until.Add(123456789 * time.Nanosecond)
	m := &metrics{prom: client, now: time.Now}
	evidence, err := m.Collect(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if got := one(t, evidence, incident.MetricRequests); text(got.Now) != "0.4" {
		t.Errorf("now = %s, want 0.4", text(got.Now))
	}
}

// Values from when Prometheus was not running all along are too low.
func TestValuesWithGapsAreNotUsual(t *testing.T) {
	f := newFake(t, "checkout")
	f.window = time.Hour // 11 earlier values
	f.series[qCoverage][0].value = func(step int) float64 {
		if step == 3 || step == 4 {
			return 15
		}
		return 20
	}
	f.series[qRequests][0].value = func(step int) float64 {
		if step == 3 || step == 4 {
			return 0.1
		}
		return 0.4
	}
	if m := one(t, mustCollect(t, f), incident.MetricRequests); m.Earlier != 9 || usualText(m.Usual) != "0.4 0.4 0.4" {
		t.Errorf("usual %s of %d, want 0.4 of 9", usualText(m.Usual), m.Earlier)
	}
}

func TestPercentile(t *testing.T) {
	nan := math.NaN()
	tests := []struct {
		name           string
		p95, perSecond func(int) float64
		now            string
		usual          string
		missing        incident.Missing
		requests       int64 // -1: not given
	}{
		{"between two edges", nowAndBefore(3.2, 0.02), always(0.4), "2-4", "0.01-0.025 0.01-0.025 0.01-0.025", "", 120},
		{"in the first bucket", always(0.0004), always(0.4), "0-0.01", "0-0.01 0-0.01 0-0.01", "", 120},
		{"on an edge", always(2), always(0.4), "0.05-2", "0.05-2 0.05-2 0.05-2", "", 120},
		{"on an edge, but for a rounding error", always(math.Nextafter(2, 3)), always(0.4), "0.05-2", "0.05-2 0.05-2 0.05-2", "", 120},
		{"on the first edge", always(0.01), always(0.4), "0-0.01", "0-0.01 0-0.01 0-0.01", "", 120},
		{"in the last bucket with two edges", always(9.9), always(0.4), "6-10", "6-10 6-10 6-10", "", 120},
		{"above the last edge", nowAndBefore(10, 0.02), always(0.4), "10+", "0.01-0.025 0.01-0.025 0.01-0.025", "", 120},
		{"usually above the last edge", nowAndBefore(0.02, 10), always(0.4), "0.01-0.025", "10+ 10+ 10+", "", 120},
		{"just enough requests", always(0.02), always(20.0 / 300), "0.01-0.025", "0.01-0.025 0.01-0.025 0.01-0.025", "", 20},
		{"too few now", always(0.02), nowAndBefore(19.0/300, 0.4), "null", "0.01-0.025 0.01-0.025 0.01-0.025", incident.TooFewRequests, 19},
		{"too few before", always(0.02), nowAndBefore(0.4, 19.0/300), "0.01-0.025", "null", "", 120},
		{"no requests now", nowAndBefore(nan, 0.02), nowAndBefore(0, 0.4), "null", "0.01-0.025 0.01-0.025 0.01-0.025", incident.NoRequests, -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, "checkout")
			f.series[qDuration][0].value, f.series[qRequests][0].value = tt.p95, tt.perSecond
			m := one(t, mustCollect(t, f), incident.MetricDuration)
			requests := int64(-1)
			if m.Requests != nil {
				requests = *m.Requests
			}
			if text(m.Now) != tt.now || usualText(m.Usual) != tt.usual || m.Missing != tt.missing || requests != tt.requests {
				t.Errorf("now %s, usual %s, missing %q, %d requests; want %s, %s, %q, %d",
					text(m.Now), usualText(m.Usual), m.Missing, requests, tt.now, tt.usual, tt.missing, tt.requests)
			}
		})
	}
}

func TestNoRequestsIsNotNoErrors(t *testing.T) {
	f := newFake(t, "checkout")
	f.series[qErrorShare][0].value = nowAndBefore(math.NaN(), 0)
	f.series[qRequests][0].value = nowAndBefore(0, 0.4)
	f.series[qDuration][0].value = nowAndBefore(math.NaN(), 0.02)
	evidence := mustCollect(t, f)
	if m := one(t, evidence, incident.MetricErrorShare); m.Now != nil || m.Missing != incident.NoRequests {
		t.Errorf("share = %s, missing %q; want none, because of no requests", text(m.Now), m.Missing)
	}
	if m := one(t, evidence, incident.MetricRequests); text(m.Now) != "0" {
		t.Errorf("requests = %s, want 0", text(m.Now))
	}

	// Values without requests do not count as earlier values.
	f.series[qErrorShare][0].value = func(step int) float64 {
		if step > 6 {
			return math.NaN()
		}
		return 0.5
	}
	if m := one(t, mustCollect(t, f), incident.MetricErrorShare); m.Earlier != 6 || usualText(m.Usual) != "0.5 0.5 0.5" {
		t.Errorf("usual = %s of %d, want 0.5 of 6", usualText(m.Usual), m.Earlier)
	}
}

func TestAllAnswersAreErrors(t *testing.T) {
	f := newFake(t, "checkout")
	f.series[qErrorShare][0].value = nowAndBefore(math.Nextafter(1, 2), math.Nextafter(1, 0))
	if m := one(t, mustCollect(t, f), incident.MetricErrorShare); text(m.Now) != "1" || usualText(m.Usual) != "1 1 1" {
		t.Errorf("share = %s, usual %s; want exactly 1", text(m.Now), usualText(m.Usual))
	}
}

// addCalls gives the shop calls from checkout to payments, and payments a database.
func addCalls(f *fake) {
	outcomes := map[string]float64{"success": 0, "timed out": 0.4, "refused": 0}
	for _, outcome := range []string{"refused", "success", "timed out"} {
		labels := fmt.Sprintf(`"service":"checkout","outcome":%q`, outcome)
		if f.service == "payments" {
			f.series[qReceived] = append(f.series[qReceived], series{labels, nowAndBefore(outcomes[outcome], 0)})
		} else if outcome != "success" {
			f.series[qFailedCalls] = append(f.series[qFailedCalls],
				series{fmt.Sprintf(`"target":"payments","outcome":%q`, outcome), nowAndBefore(outcomes[outcome], 0)})
		}
	}
	if f.service == "payments" {
		f.series[qTransactions] = []series{{`"outcome":"cannot connect"`, always(0)}}
		f.series[qConnections] = []series{{"", nowAndBefore(3, 1)}}
		f.series[qLimit] = []series{{"", always(5)}}
	}
}

func TestSilence(t *testing.T) {
	frozen := func(service string) func(*fake) {
		return func(f *fake) {
			for i, s := range f.series[qUp] {
				if strings.Contains(s.labels, `"service":"`+service+`"`) {
					f.series[qUp][i].value = always(0)
				}
			}
		}
	}
	tests := []struct {
		name          string
		edit          func(*fake)
		own, received incident.Missing // of payments' own numbers, and of what checkout counted
	}{
		{"all is well", func(*fake) {}, "", ""},
		{"payments is silent", frozen("payments"), incident.MissingSilent, ""},
		{"payments is gone", func(f *fake) { f.remove("payments") }, incident.MissingGone, ""},
		{"its caller is silent", frozen("checkout"), "", incident.MissingSilent},
		{"its caller is gone", func(f *fake) { f.remove("checkout") }, "", incident.MissingGone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, "payments")
			addCalls(f)
			tt.edit(f)
			seen := map[string]int{}
			for _, e := range mustCollect(t, f) {
				if e.Fact.Kind != incident.FactMetric {
					continue
				}
				seen[e.Fact.Subject]++
				want := tt.own
				if e.Fact.Subject == incident.MetricCallsReceived {
					want = tt.received
				}
				m := e.Fact.Metric
				if m.Missing != want || (m.Now == nil) != (want != "") {
					t.Errorf("%s: now %s, missing %q; want missing %q", e.Fact.Subject, text(m.Now), m.Missing, want)
				}
				if m.Usual == nil {
					t.Errorf("%s: the usual value is lost", e.Fact.Subject)
				}
			}
			if len(seen) != 6 || seen[incident.MetricCallsReceived] != 3 {
				t.Errorf("facts = %v, want 6 numbers, with 3 outcomes of calls received", seen)
			}
		})
	}
}

func TestCallsAndDatabase(t *testing.T) {
	f := newFake(t, "payments")
	addCalls(f)
	evidence := mustCollect(t, f)
	m := one(t, evidence, incident.MetricConnections)
	if text(m.Now) != "3" || usualText(m.Usual) != "1 1 1" || m.Limit == nil || *m.Limit != 5 {
		t.Errorf("connections = %+v, want 3 of 5, usually 1", m)
	}
	// What was not always 0 comes first.
	received := only(evidence, incident.MetricCallsReceived)
	if of := received[0].Fact.Metric.Of; of != (incident.Of{Caller: "checkout", Outcome: "timed out"}) {
		t.Errorf("first call received is %+v, want the ones that timed out", of)
	}

	f = newFake(t, "checkout")
	addCalls(f)
	failed := only(mustCollect(t, f), incident.MetricFailedCalls)
	if len(failed) != 2 || failed[0].Fact.Metric.Of != (incident.Of{Target: "payments", Outcome: "timed out"}) || text(failed[0].Fact.Metric.Now) != "0.4" {
		t.Errorf("failed calls = %+v, want 0.4 timed out first", failed)
	}
}

func TestRawIsPrometheussOwnAnswer(t *testing.T) {
	f := newFake(t, "checkout")
	f.window = 10 * time.Minute
	e := only(mustCollect(t, f), incident.MetricDuration)[0]
	var raw map[string]struct {
		Metric map[string]string `json:"metric"`
		Values [][]any           `json:"values"`
	}
	if err := json.Unmarshal(e.Raw, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) != 2 || len(raw[qDuration].Values) != 2 || raw[qDuration].Values[1][1] != "0.02" || raw[qRequests].Metric["route"] != "/orders" {
		t.Errorf("raw = %s, want the series for the percentile and for the requests", e.Raw)
	}
	for _, want := range []string{"histogram_quantile(0.95", " from 2020-03-01T11:55:00Z to 2020-03-01T12:00:00Z every 5m0s", " and sum by (method, route) (rate("} {
		if !strings.Contains(e.Query, want) {
			t.Errorf("query = %s, want it to contain %q", e.Query, want)
		}
	}
}

func TestStrangeNumbersAreErrors(t *testing.T) {
	for name, edit := range map[string]func(*fake){
		"infinite":                   func(f *fake) { f.series[qRequests][0].value = always(math.Inf(1)) },
		"NaN requests":               func(f *fake) { f.series[qRequests][0].value = always(math.NaN()) },
		"below zero":                 func(f *fake) { f.series[qRequests][0].value = always(-1) },
		"share above 1":              func(f *fake) { f.series[qErrorShare][0].value = always(1.5) },
		"no route":                   func(f *fake) { f.series[qRequests][0].labels = `"method":"GET"` },
		"durations without requests": func(f *fake) { f.series[qRequests] = nil },
		"durations without edges":    func(f *fake) { f.series[qEdges] = nil },
		"an edge that is a word":     func(f *fake) { f.series[qEdges][0].labels = `"le":"small"` },
		"connections without limit":  func(f *fake) { f.series[qConnections] = []series{{"", always(1)}} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, "checkout")
			edit(f)
			if status, evidence, _ := collectFrom(t, f); status != 502 || len(evidence) != 0 {
				t.Errorf("got %d and %d facts, want 502", status, len(evidence))
			}
		})
	}
}

// Nidana may not import the shop's code. But a name that the shop does not use
// would make a query silently find nothing, so compare them with its source.
func TestNamesAreTheShopsOwn(t *testing.T) {
	var source strings.Builder
	for _, pattern := range []string{"../../shop/internal/*/*.go", "../../shop/*/server.go"} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("no files match %s: %v", pattern, err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			source.Write(data)
		}
	}
	names := []string{
		"shop_http_requests_total", "shop_http_request_duration_seconds", "shop_calls_total",
		"shop_db_transactions_total", "shop_db_connections_in_use", "shop_db_connections_limit",
	}
	for _, name := range names {
		if !strings.Contains(source.String(), `"`+name+`"`) {
			t.Errorf("the shop has no metric %s", name)
		}
	}
	for _, want := range []string{
		`{"method", "route", "status"}`, `{"target", "outcome"}`, `{"outcome"}`,
		`success = "success"`, `refused = "refused"`, `"GET /healthz"`, `"GET /readyz"`, `"GET /metrics"`,
	} {
		if !strings.Contains(strings.Join(strings.Fields(source.String()), " "), want) {
			t.Errorf("the shop's code no longer has %s", want)
		}
	}

	// And no query uses a metric that is not in the list above.
	for name, q := range newQueries(newFake(t, "checkout").request()) {
		rest := q.expr
		for _, known := range names {
			rest = strings.ReplaceAll(rest, known, "")
		}
		if strings.Contains(rest, "shop_") {
			t.Errorf("query %s uses an unknown metric: %s", name, q.expr)
		}
	}
}
