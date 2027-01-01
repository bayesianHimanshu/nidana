package brief

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

func ptr[T any](v T) *T { return &v }

func between(from, to float64) incident.Range { return incident.Range{From: from, To: &to} }

func state(id, value string, seen time.Time, answered *time.Time) incident.Evidence {
	return incident.Evidence{ID: id, Fact: incident.Fact{
		Kind: incident.FactState, ServiceID: "checkout", Subject: "checkout-1", Value: value, Time: until,
		State: &incident.State{LastSeen: seen, LastAnswered: answered},
	}}
}

// number returns a metric fact of checkout with 287 earlier values.
func number(id, name string, of incident.Of, now, median, lowest, highest float64) incident.Evidence {
	return incident.Evidence{ID: id, Fact: incident.Fact{
		Kind: incident.FactMetric, ServiceID: "checkout", Subject: name, Time: until,
		Metric: &incident.Metric{
			Of: of, Unit: incident.UnitOf(name), Now: ptr(incident.Exactly(now)), Earlier: 287,
			Usual: &incident.Usual{Median: incident.Exactly(median), Lowest: incident.Exactly(lowest), Highest: incident.Exactly(highest)},
		},
	}}
}

func TestStateText(t *testing.T) {
	today := time.Date(2026, time.December, 24, 14, 23, 45, 0, time.UTC)
	before := time.Date(2026, time.December, 22, 9, 5, 59, 0, time.UTC)
	for _, tt := range []struct {
		e    incident.Evidence
		want string
	}{
		{state("E1", incident.StateAnswering, until, &until), "checkout-1: answering"},
		{state("E1", incident.StateNotAnswering, until, &today), "checkout-1: there, but not answering; last answered about 14:23 UTC"},
		{state("E1", incident.StateNotAnswering, until, nil), "checkout-1: there, but not answering; no answer in the 7 days before"},
		{state("E1", incident.StateGone, today, &before), "gone: no pod now; last seen about 14:23 UTC as checkout-1; last answered about 2026-12-22 09:05 UTC"},
	} {
		if got := stateText(tt.e.Fact); got != tt.want {
			t.Errorf("got  %q\nwant %q", got, tt.want)
		}
	}
}

// Rounding must never turn something into nothing, or almost all into all.
func TestValueText(t *testing.T) {
	for _, tt := range []struct {
		unit string
		v    float64
		want string
	}{
		{"share", 0, "0%"},
		{"share", 1e-12, "under 0.1%"},
		{"share", 0.0009999, "under 0.1%"},
		{"share", 0.001, "0.1%"},
		{"share", 0.0213, "2.1%"},
		{"share", 0.999, "99.9%"},
		{"share", 0.9991, "over 99.9%"},
		{"share", math.Nextafter(1, 0), "over 99.9%"},
		{"share", 1, "100%"},
		{"per_second", 0, "0"},
		{"per_second", 1e-9, "under 0.001"},
		{"per_second", 0.00333, "0.003"},
		{"per_second", 0.0996, "0.1"},
		{"per_second", 0.404, "0.4"},
		{"per_second", 12.345, "12.35"},
		{"seconds", 0, "0ms"},
		{"seconds", 1e-7, "under 0.1ms"},
		{"seconds", 0.0025, "2.5ms"},
		{"seconds", 0.7, "700ms"},
		{"seconds", 1.5, "1.5s"},
		{"seconds", 10, "10s"},
		{"connections", 5, "5"},
	} {
		if got := valueText(tt.v, tt.unit); got != tt.want {
			t.Errorf("%v %s = %q, want %q", tt.v, tt.unit, got, tt.want)
		}
	}
}

func TestRangeText(t *testing.T) {
	for want, r := range map[string]incident.Range{
		"2s to 4s":      between(2, 4),
		"up to 1ms":     between(0, 0.001),
		"more than 10s": {From: 10},
		"5s":            incident.Exactly(5),
	} {
		if got := rangeText(r, "seconds"); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// Every reason for a missing number must read differently, and none like a 0.
func TestMissingNumbers(t *testing.T) {
	missing := func(name string, of incident.Of, why incident.Missing, requests *int64) incident.Fact {
		f := number("E1", name, of, 0, 1, 1, 1).Fact
		f.Metric.Now, f.Metric.Missing, f.Metric.Requests = nil, why, requests
		return f
	}
	route := incident.Of{Method: "GET", Route: "/"}
	for want, f := range map[string]incident.Fact{
		"missing, because checkout is not answering":          missing(incident.MetricRequests, route, incident.MissingSilent, nil),
		"missing, because checkout is gone":                   missing(incident.MetricRequests, route, incident.MissingGone, nil),
		"missing, because storefront is gone":                 missing(incident.MetricCallsReceived, incident.Of{Caller: "storefront", Outcome: "cut"}, incident.MissingGone, nil),
		"missing, because Prometheus has no value for it now": missing(incident.MetricRequests, route, incident.NoData, nil),
		"no requests":                           missing(incident.MetricErrorShare, route, incident.NoRequests, nil),
		"too few requests (7) for a percentile": missing(incident.MetricDuration, route, incident.TooFewRequests, ptr(int64(7))),
	} {
		if got := nowText(f); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestUsualText(t *testing.T) {
	m := number("E1", incident.MetricRequests, incident.Of{}, 1, 1, 1, 1).Fact.Metric
	m.Usual, m.Earlier = nil, 3
	if got, want := usualText(m, 287), "not enough history (3 earlier values, 6 needed)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestOnsetText(t *testing.T) {
	noon := time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)
	span := func(after, by time.Duration) *incident.Span {
		return &incident.Span{After: noon.Add(-after), By: noon.Add(-by)}
	}
	before := &incident.Spread{Lowest: 0, Highest: 0.04}
	for _, tt := range []struct {
		name  string
		onset *incident.Onset
		now   time.Time
		want  string
	}{
		{"none, as in an old run", nil, noon, ""},
		{"known", &incident.Onset{Between: span(100*time.Minute, 90*time.Minute), Before: before}, noon,
			"; left its earlier range (0% to 4%) between 10:20 and 10:30 UTC"},
		{"rounded away from each other", &incident.Onset{Between: span(99*time.Minute+time.Second, 90*time.Minute-time.Second), Before: before}, noon,
			"; left its earlier range (0% to 4%) between 10:20 and 10:31 UTC"},
		{"always the same before", &incident.Onset{Between: span(100*time.Minute, 90*time.Minute), Before: &incident.Spread{}}, noon,
			"; left its earlier range (0%) between 10:20 and 10:30 UTC"},
		{"the day before", &incident.Onset{Between: span(100*time.Minute, 90*time.Minute), Before: before}, noon.Add(12 * time.Hour),
			"; left its earlier range (0% to 4%) between 2026-12-24 10:20 and 2026-12-24 10:30 UTC"},
		{"earlier", &incident.Onset{Unknown: incident.OnsetEarlier}, noon, "; start not known: it began before the part we looked at closely"},
		{"earlier, with the range", &incident.Onset{Unknown: incident.OnsetEarlier, Before: before, BeforeValues: 200}, noon,
			"; start not known: it began before the part we looked at closely; before the change: 0% to 4%, from 200 values"},
		{"few, with the range", &incident.Onset{Unknown: incident.OnsetTooFew, Before: &incident.Spread{}, BeforeValues: 3}, noon,
			"; start not known: too few values before it; before the change: 0%, from 3 values"},
		{"only one", &incident.Onset{Unknown: incident.OnsetTooFew, Before: before, BeforeValues: 1}, noon,
			"; start not known: too few values before it; before the change: 0% to 4%, from 1 value"},
		{"gap", &incident.Onset{Unknown: incident.OnsetGap}, noon, "; start not known: values are missing around it"},
		{"few", &incident.Onset{Unknown: incident.OnsetTooFew}, noon, "; start not known: too few values before it"},
		{"recent", &incident.Onset{Unknown: incident.OnsetTooRecent}, noon, "; start not known: too recent to tell from one odd minute"},
		{"faint", &incident.Onset{Unknown: incident.OnsetTooFaint}, noon, "; start not known: too faint to tell"},
		{"in and out", &incident.Onset{Unknown: incident.OnsetInAndOut}, noon, "; start not known: it went in and out of its range"},
	} {
		e := number("E1", incident.MetricErrorShare, incident.Of{Method: "GET", Route: "/products"}, 0.5, 0.01, 0, 0.5)
		e.Fact.Time, e.Fact.Metric.Onset = tt.now, tt.onset
		if got := onsetText(e.Fact); got != tt.want {
			t.Errorf("%s: got  %q\nwant %q", tt.name, got, tt.want)
		}
		var b strings.Builder
		writeNumbers(&b, "Title", []incident.Evidence{e}, 287, "")
		mixed := ""
		if e.Fact.Metric.UsualIsMixed() {
			mixed = ", which includes values from after the change"
		}
		if want := "  50%  usual 1% (0% to 50%)" + mixed + tt.want + "\n"; !strings.HasSuffix(b.String(), want) {
			t.Errorf("%s: the line is %q, want it to end in %q", tt.name, b.String(), want)
		}
	}
}

func TestFirstText(t *testing.T) {
	e := number("E1", incident.MetricErrorShare, incident.Of{Method: "GET", Route: "/products"}, 0.5, 0, 0, 0)
	if got := firstText(e.Fact); got != "" {
		t.Errorf("not known, but got %q", got)
	}
	at := time.Date(2026, time.December, 24, 10, 19, 5, 0, time.UTC)
	e.Fact.Time, e.Fact.Metric.FirstCounted = at.Add(time.Hour), &incident.Span{After: at, By: at.Add(15 * time.Second)}
	if got, want := firstText(e.Fact), "; first counted between 10:19:05 and 10:19:20 UTC"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestConnectionsShowTheirLimit(t *testing.T) {
	f := number("E1", incident.MetricConnections, incident.Of{}, 5, 1, 1, 2).Fact
	f.Metric.Limit = ptr(5.0)
	if got := nowText(f) + " " + usualText(f.Metric, 287); got != "5 of 5 usual 1 (1 to 2)" {
		t.Errorf("got %q", got)
	}
}

// Only numbers that are exactly 0 may share a line.
func TestOnlyTrueZerosAreFolded(t *testing.T) {
	to := func(outcome string) incident.Of { return incident.Of{Target: "payments", Outcome: outcome} }
	calls := func(edit func(second *incident.Metric)) string {
		numbers := []incident.Evidence{
			number("E1", incident.MetricFailedCalls, to("cut"), 0, 0, 0, 0),
			number("E2", incident.MetricFailedCalls, to("refused"), 0, 0, 0, 0),
		}
		edit(numbers[1].Fact.Metric)
		var b strings.Builder
		writeNumbers(&b, "Calls", numbers, 287, "")
		return b.String()
	}
	if got := calls(func(*incident.Metric) {}); !strings.Contains(got, "[E1-E2] to payments, cut, refused: 0 now and in all earlier values") {
		t.Errorf("two zeros are not folded:\n%s", got)
	}
	for name, edit := range map[string]func(*incident.Metric){
		"almost 0 now":     func(m *incident.Metric) { m.Now = ptr(incident.Exactly(1e-9)) },
		"almost 0 before":  func(m *incident.Metric) { m.Usual.Highest = incident.Exactly(1e-9) },
		"too little known": func(m *incident.Metric) { m.Usual, m.Earlier = nil, 2 },
		"missing now":      func(m *incident.Metric) { m.Now, m.Missing = nil, incident.MissingSilent },
		"another target":   func(m *incident.Metric) { m.Of.Target = "inventory" },
	} {
		if got := calls(edit); !strings.Contains(got, "[E1] ") || !strings.Contains(got, "[E2] ") {
			t.Errorf("%s: folded:\n%s", name, got)
		}
	}

	silent := []incident.Evidence{
		number("E1", incident.MetricFailedCalls, to("cut"), 0, 0, 0, 0),
		number("E2", incident.MetricFailedCalls, to("refused"), 0, 0, 0, 0),
	}
	for _, e := range silent {
		e.Fact.Metric.Now, e.Fact.Metric.Missing = nil, incident.MissingSilent
	}
	var b strings.Builder
	writeNumbers(&b, "Calls", silent, 287, "")
	if got := b.String(); !strings.Contains(got, "missing, because checkout is not answering; 0 in all earlier values") || strings.Contains(got, "0 now") {
		t.Errorf("missing numbers read like 0:\n%s", got)
	}
}

// The brief describes. It does not judge.
func TestNoVerdicts(t *testing.T) {
	got := write(t, testRun(), []incident.Evidence{
		state("E1", incident.StateNotAnswering, until, nil),
		number("E2", incident.MetricErrorShare, incident.Of{Method: "GET", Route: "/"}, 1, 0, 0, 0),
	}, "runs/x")
	for _, word := range []string{"abnormal", "high ", "bad", "unhealthy", "\x1b"} {
		if strings.Contains(got, word) {
			t.Errorf("the brief says %q:\n%s", word, got)
		}
	}
}
