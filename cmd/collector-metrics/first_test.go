package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/prom"
)

// row is one series as Prometheus collected it: one value for every 15 seconds,
// written as text. "." is no value.
type row struct{ pod, values string }

// base is when the first value of every row was collected.
var base = until.Add(-10 * time.Minute)

func (r row) series() prom.Series {
	s := prom.Series{Labels: map[string]string{"pod": r.pod}}
	for i, v := range strings.Fields(r.values) {
		if v != "." {
			p := prom.Point{Time: base.Add(time.Duration(i) * scrapeInterval)}
			_, _ = fmt.Sscan(v, &p.Value)
			s.Points = append(s.Points, p)
		}
	}
	return s
}

func TestFindFirst(t *testing.T) {
	tests := []struct {
		name     string
		counters []row
		scrapes  []row
		want     int // the first event is between this value and the one before it; 0 if not known
	}{
		{"it goes up", []row{{"a", "0 0 0 2 5"}}, []row{{"a", "1 1 1 1 1"}}, 3},
		{"the series appears with the first event", []row{{"a", ". . . 1 5"}}, []row{{"a", "1 1 1 1 1"}}, 3},
		{"there is an old count", []row{{"a", "7 7 7 8 9"}}, []row{{"a", "1 1 1 1 1"}}, 3},
		{"the counter restarted", []row{{"a", "7 7 0 0 1"}}, []row{{"a", "1 1 1 1 1"}}, 4},
		{"it restarted and counted at once", []row{{"a", "7 7 3 3 3"}}, []row{{"a", "1 1 1 1 1"}}, 2},
		{"it restarted without the series", []row{{"a", "7 7 . . 1"}}, []row{{"a", "1 1 1 1 1"}}, 4},
		{"a scrape failed just before", []row{{"a", "0 0 . 1 1"}}, []row{{"a", "1 1 0 1 1"}}, -3}, // between 1 and 3
		{"the pod was replaced", []row{{"a", "0 0 0"}, {"b", ". . . . . . 0 1"}}, []row{{"a", "1 1 1"}, {"b", ". . . . . . 1 1"}}, 7},
		{"the earliest of two pods", []row{{"a", "0 0 0 0 1"}, {"b", "0 0 1 1 1"}}, []row{{"a", "1 1 1 1 1"}, {"b", "1 1 1 1 1"}}, 2},
		{"a new pod had it at the first scrape, and does not say when it started", []row{{"b", ". . . . . . 4 5"}}, []row{{"a", "1 1 1"}, {"b", ". . . . . . 1 1"}}, 0},
		{"it never went up", []row{{"a", "7 7 7"}}, []row{{"a", "1 1 1"}}, 0},
		{"no counter", nil, []row{{"a", "1 1 1"}}, 0},
		{"a pod we know nothing about", []row{{"c", "0 0 1"}}, []row{{"a", "1 1 1"}}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var counters, scrapes []prom.Series
			for _, r := range tt.counters {
				counters = append(counters, r.series())
			}
			for _, r := range tt.scrapes {
				scrapes = append(scrapes, r.series())
			}
			f := &first{since: base}
			if found := f.find(counters, scrapes, base) && f.combine(nil, base); found != (tt.want != 0) {
				t.Fatalf("found = %v: %+v", found, f.span)
			}
			if tt.want == 0 {
				return
			}
			by, wide := tt.want, 1
			if by < 0 {
				by, wide = -by, 2
			}
			want := incident.Span{After: base.Add(time.Duration(by-wide) * scrapeInterval), By: base.Add(time.Duration(by) * scrapeInterval)}
			if f.span != want {
				t.Errorf("got %v, want %v", f.span, want)
			}
		})
	}

	// One event long before the others, which only made the series appear.
	alone := row{"a", ". 1 1 1"}.series()
	up := row{"a", "1 1 1 1"}.series()
	f := &first{since: base.Add(20 * time.Minute)}
	if f.find([]prom.Series{alone}, []prom.Series{up}, base) {
		t.Errorf("an event long before the others was taken for the first one: %v", f.span)
	}
}

// at is a moment on the day of the tests, with milliseconds.
func at(clock string) time.Time {
	t, err := time.Parse("2006-01-02 15:04:05.999", "2020-03-01 "+clock)
	if err != nil {
		panic(err)
	}
	return t
}

// counted is a series of collected values, one every 15 seconds from a moment on.
func counted(labels, from string, values ...float64) string {
	var out []string
	for i, v := range values {
		out = append(out, fmt.Sprintf(`[%.3f,"%v"]`, float64(at(from).UnixMilli())/1000+float64(i)*15, v))
	}
	return fmt.Sprintf(`{"metric":{%s},"values":[%s]}`, labels, strings.Join(out, ","))
}

// repeat returns n times the value v, and then the others.
func repeat(n int, v float64, then ...float64) []float64 {
	return append(slices.Repeat([]float64{v}, n), then...)
}

// A release replaces a pod, and the new one fails from its first request on. So its
// first scrape already has failures, and only the start of its process says since
// when that is possible.
func TestFirstCountedInNewPod(t *testing.T) {
	const oldPod, newPod, otherNew = `"pod":"checkout-old"`, `"pod":"checkout-new"`, `"pod":"checkout-other"`
	// Of the old pod: 10 failures from long ago, in every scrape.
	oldBad, oldUp := counted(oldPod+`,"status":"503"`, "09:55:08", repeat(420, 10)...), counted(oldPod, "09:55:08", repeat(420, 1)...)
	newBad, newUp := counted(newPod+`,"status":"502"`, "11:40:41.2", 1, 5, 9), counted(newPod, "11:40:41.2", 1, 1, 1)
	started := func(labels, scrape string, start time.Time) string {
		return counted(labels, scrape, float64(start.UnixMilli())/1000)
	}
	newStarted := started(newPod, "11:40:41.2", at("11:40:32.54"))

	tests := []struct {
		name       string
		bad, up    []string
		started    map[string]string // by pod
		after, by  string            // empty if not known
		raw        []string          // the names of the series, besides those of the rates
		startsAsks int32
	}{
		{
			name: "a pod is replaced", bad: []string{oldBad, newBad}, up: []string{oldUp, newUp},
			started: map[string]string{"checkout-new": newStarted}, startsAsks: 1,
			after: "11:40:32", by: "11:40:42", raw: []string{"counter_2", "scrapes_checkout", "started_checkout-new"},
		},
		{
			name: "it does not say when it started", bad: []string{oldBad, newBad}, up: []string{oldUp, newUp}, startsAsks: 1,
		},
		{
			name: "it says it started at the scrape", bad: []string{newBad}, up: []string{newUp}, startsAsks: 1,
			started: map[string]string{"checkout-new": started(newPod, "11:40:41.2", at("11:40:41.2"))},
		},
		{
			name: "it says it started after the scrape", bad: []string{newBad}, up: []string{newUp}, startsAsks: 1,
			started: map[string]string{"checkout-new": started(newPod, "11:40:41.2", at("11:40:50"))},
		},
		{
			name: "it started before we began looking", bad: []string{newBad}, up: []string{newUp}, startsAsks: 1,
			started: map[string]string{"checkout-new": started(newPod, "11:40:41.2", at("09:30:00"))},
		},
		{
			// It was silent from the start, so it is not a new pod.
			name: "an old pod answers again", bad: []string{newBad}, startsAsks: 0,
			up:      []string{counted(newPod, "09:55:11.2", repeat(422, 0, 1, 1, 1)...)},
			started: map[string]string{"checkout-new": newStarted},
		},
		{
			// It was scraped later, but started earlier.
			name: "two new pods overlap", startsAsks: 2,
			bad: []string{newBad, counted(otherNew, "11:40:44", 2, 3)},
			up:  []string{newUp, counted(otherNew, "11:40:44", 1, 1)},
			started: map[string]string{
				"checkout-new": newStarted, "checkout-other": started(otherNew, "11:40:44", at("11:40:30.99")),
			},
			after: "11:40:30", by: "11:40:42",
			raw: []string{"counter_2", "scrapes_checkout", "counter_2_other_pod", "scrapes_checkout_other_pod", "started_checkout-other"},
		},
		{
			name: "the second pod started after the first event", startsAsks: 2,
			bad: []string{newBad, counted(otherNew, "11:42:44", 2, 3)},
			up:  []string{newUp, counted(otherNew, "11:42:44", 1, 1)},
			started: map[string]string{
				"checkout-new": newStarted, "checkout-other": started(otherNew, "11:42:44", at("11:42:30")),
			},
			after: "11:40:32", by: "11:40:42", raw: []string{"counter_2", "scrapes_checkout", "started_checkout-new"},
		},
		{
			name: "a new pod and an older one that missed a scrape", startsAsks: 1,
			bad:     []string{newBad, counted(oldPod, "09:55:08", repeat(423, 0, 3, 4)...)},
			up:      []string{newUp, counted(oldPod, "09:55:08", slices.Concat(repeat(421, 1), repeat(2, 0), repeat(2, 1))...)},
			started: map[string]string{"checkout-new": newStarted},
			// The old pod answered at 11:40:08 and then not until 11:40:53.
			after: "11:40:08", by: "11:40:42",
			raw: []string{"counter_2", "scrapes_checkout", "counter_2_other_pod", "scrapes_checkout_other_pod"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var startsAsked atomic.Int32
			f := newFake(t, "checkout")
			f.minute = shop{perMinute: steady, share: jump(19.4, 0, 0.4), stopped: never, hours: 25}.answers(0.1)
			f.collected = func(selector string) string {
				if of, isStart := strings.CutPrefix(selector, `process_start_time_seconds{job="shop",service="checkout",pod="`); isStart {
					startsAsked.Add(1)
					return tt.started[strings.TrimSuffix(of, `"}`)]
				}
				if strings.HasPrefix(selector, "up{") {
					return strings.Join(tt.up, ",")
				}
				return strings.Join(tt.bad, ",")
			}
			e := only(mustCollect(t, f), incident.MetricErrorShare)[0]
			if n := startsAsked.Load(); n != tt.startsAsks {
				t.Errorf("asked %d times when a process started, want %d", n, tt.startsAsks)
			}
			got := e.Fact.Metric.FirstCounted
			if tt.after == "" {
				if got != nil {
					t.Errorf("first counted = %v, want no time", got)
				}
				return
			}
			if want := (incident.Span{After: at(tt.after), By: at(tt.by)}); got == nil || *got != want {
				t.Fatalf("first counted = %v, want %v", got, want)
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(e.Raw, &raw); err != nil {
				t.Fatal(err)
			}
			for _, name := range tt.raw {
				if len(raw[name]) < 20 {
					t.Errorf("raw has no %s", name)
				}
			}
			if len(raw) != 2+len(tt.raw) {
				t.Errorf("raw has %d series, want %d", len(raw), 2+len(tt.raw))
			}
			if n := strings.Count(e.Query, "up{"); n != 1 {
				t.Errorf("the query names up %d times: %s", n, e.Query)
			}
		})
	}
}

// collectedFrom answers the queries for the collected values of a shop's failures.
func collectedFrom(s shop, phase float64) func(string) string {
	all := s.scrapes(phase)
	return func(selector string) string {
		var values []string
		for _, scrape := range all {
			value := scrape.bad
			if strings.HasPrefix(selector, "up{") {
				value = 1
			}
			// The series appears with the first failure.
			if scrape.at < 125 && value > 0 {
				at := float64(until.UnixMilli())/1000 - scrape.at*60
				values = append(values, fmt.Sprintf(`[%.3f,"%v"]`, at, value))
			}
		}
		if len(values) == 0 {
			return ""
		}
		return `{"metric":{"pod":"checkout-1"},"values":[` + strings.Join(values, ",") + `]}`
	}
}

func TestFirstCounted(t *testing.T) {
	s := shop{perMinute: steady, share: jump(20.3, 0, 0.4), stopped: never, hours: 25}
	f := newFake(t, "checkout")
	f.minute, f.collected = s.answers(0.1), collectedFrom(s, 0.1)
	e := only(mustCollect(t, f), incident.MetricErrorShare)[0]
	got := e.Fact.Metric.FirstCounted
	if got == nil || !lies(got, 20.3) || got.By.Sub(got.After) > 17*time.Second {
		t.Fatalf("first counted = %v, but it began 20.3 minutes before %s", got, until)
	}
	if n := f.asked.Load(); n != 2 {
		t.Errorf("%d queries for collected values, want 2", n)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(e.Raw, &raw); err != nil || len(raw) != 4 || len(raw["scrapes_checkout"]) < 100 {
		t.Errorf("raw has %d series: %v", len(raw), err)
	}
	if !strings.Contains(e.Query, `up{job="shop",service="checkout"} from 2020-03-01T09:55:00Z to 2020-03-01T12:00:00Z as collected`) {
		t.Errorf("the query does not say what was asked: %s", e.Query)
	}
}

// There were a few failures from about 2 hours ago on, and far more since 30 minutes.
// The first one of all says nothing about when the number left its range, and next
// to an onset it would look as if it did.
func TestFirstCountedOfSomethingOlder(t *testing.T) {
	f := newFake(t, "checkout")
	s := shop{perMinute: steady, stopped: never, hours: 25, share: func(ago float64) float64 {
		return during(124.8, 115, 0, 0.02)(ago) + jump(115, 0, 0.01)(ago) + jump(30.3, 0, 0.4)(ago)
	}}
	f.minute, f.collected = s.answers(0.1), collectedFrom(s, 0.1)
	m := one(t, mustCollect(t, f), incident.MetricErrorShare)
	if m.Onset == nil || m.Onset.Before == nil || m.Onset.Before.Highest == 0 || m.FirstCounted != nil {
		t.Errorf("onset = %+v, first counted = %v; want a range that is not only 0, and nothing counted first", m.Onset, m.FirstCounted)
	}
}

// Only a number that was always 0 is worth more queries.
func TestFirstCountedIsNotAskedFor(t *testing.T) {
	for name, share := range map[string]func(float64) float64{
		"all is well":        jump(0, 0, 0),
		"never zero":         jump(20, 0.02, 0.4),
		"it was 0 again":     func(ago float64) float64 { return during(60, 50, 0, 0.4)(ago) + jump(20, 0, 0.4)(ago) },
		"too little history": during(115, 0, 0, 0.4),
	} {
		f := newFake(t, "checkout")
		f.window = 2 * time.Hour
		f.minute = shop{perMinute: steady, share: share, stopped: never, hours: 3}.answers(0.1)
		m := one(t, mustCollect(t, f), incident.MetricErrorShare)
		if n := f.asked.Load(); n != 0 || m.FirstCounted != nil {
			t.Errorf("%s: %d queries for collected values; first counted %v", name, n, m.FirstCounted)
		}
	}
}

// The values of a real release, as Prometheus had them.
func TestFirstOfRealRelease(t *testing.T) {
	day := time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC)
	clock := func(h, m, s int) time.Time {
		return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second)
	}
	series := func(pod string, start time.Time, values ...float64) prom.Series {
		s := prom.Series{Labels: map[string]string{"pod": pod}}
		for i, v := range values {
			s.Points = append(s.Points, prom.Point{Time: start.Add(time.Duration(i) * scrapeInterval), Value: v})
		}
		return s
	}
	from, scrape := clock(8, 35, 0), clock(10, 20, 41)
	counters := []prom.Series{series("old", clock(8, 35, 8), repeat(420, 10)...), series("new", scrape, 1, 5)}
	scrapes := []prom.Series{series("old", clock(8, 35, 8), repeat(420, 1)...), series("new", scrape, 1, 1)}

	f := &first{since: clock(10, 21, 0)}
	if !f.find(counters, scrapes, from) || len(f.pods) != 1 || !f.pods[0].isNew(from) {
		t.Fatalf("want only the first event of the new pod, got %+v", f.pods)
	}
	f.pods[0].started = "started_new"
	if !f.combine(map[string][]prom.Series{"started_new": {series("new", scrape, 1798712432.54)}}, from) {
		t.Fatal("found no time")
	}
	if want := (incident.Span{After: clock(10, 20, 32), By: scrape}); f.span != want {
		t.Errorf("got %v, want %v", f.span, want)
	}
}
