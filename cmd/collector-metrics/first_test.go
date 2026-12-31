package main

import (
	"encoding/json"
	"fmt"
	"strings"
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
		{"a new pod had it at the first scrape", []row{{"b", ". . . . . . 4 5"}}, []row{{"a", "1 1 1"}, {"b", ". . . . . . 1 1"}}, 0},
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
			if found := f.find(counters, scrapes, base); found != (tt.want != 0) {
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
