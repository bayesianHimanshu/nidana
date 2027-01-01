package main

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// shop is a made-up service with one route. It counts its requests, and
// Prometheus collects the counters every 15 seconds. We know when its fault
// really began, so we can check the answer.
//
// All times in it are minutes before until, so a bigger number is longer ago.
type shop struct {
	perMinute func(ago float64) float64 // requests
	share     func(ago float64) float64 // of the requests, how many get a 5xx
	stopped   func(ago float64) bool    // Prometheus was not running
	random    *rand.Rand                // nil: no noise, so exactly the expected number
	hours     int                       // how long ago it started
}

// steady is the traffic of the shop on the owner's cluster.
func steady(float64) float64 { return 26 }

func never(float64) bool { return false }

// jump is a share that goes from one value to another at once.
func jump(start, from, to float64) func(float64) float64 {
	return func(ago float64) float64 {
		if ago > start {
			return from
		}
		return to
	}
}

// rise is a share that takes some minutes to go from one value to another.
func rise(start, length, from, to float64) func(float64) float64 {
	return func(ago float64) float64 {
		done := min(max(start-ago, 0)/length, 1)
		return from + done*(to-from)
	}
}

// during is one share for a while, and another one before and after.
func during(start, end, normal, then float64) func(float64) float64 {
	return func(ago float64) float64 {
		if ago <= start && ago > end {
			return then
		}
		return normal
	}
}

// scrape is what Prometheus collected at one moment.
type scrape struct {
	at            float64 // minutes before until
	requests, bad float64 // counted since the service started
}

// scrapes returns everything Prometheus collected, oldest first. phase is how
// many minutes ago the last one is.
func (s shop) scrapes(phase float64) []scrape {
	const every = 0.25
	var out []scrape
	var now scrape
	for i := s.hours * 60 * 4; i >= 0; i-- {
		now.at = phase + float64(i)*every
		middle := now.at + every/2 // of the 15 seconds that this scrape adds
		n, share := s.perMinute(middle)*every, s.share(middle)
		bad, good := s.count(n*share), s.count(n*(1-share))
		now.bad += bad
		now.requests += bad + good
		if !s.stopped(now.at) {
			out = append(out, now)
		}
	}
	return out
}

// count returns how many events there are when this many are expected, by chance.
func (s shop) count(expected float64) float64 {
	if s.random == nil {
		return expected
	}
	// Knuth's way to draw from a Poisson distribution.
	n, limit := 0.0, math.Exp(-expected)
	for p := s.random.Float64(); p > limit; p *= s.random.Float64() {
		n++
	}
	return n
}

// inWindow returns the scrapes of the 5 minutes before a moment.
func inWindow(all []scrape, ago int) []scrape {
	first, _ := slices.BinarySearchFunc(all, float64(ago)+5, func(s scrape, ago float64) int {
		if s.at >= ago { // too old
			return -1
		}
		return 1
	})
	last := first
	for last < len(all) && all[last].at >= float64(ago) {
		last++
	}
	return all[first:last]
}

// rate does what rate(...[5m]) does in Prometheus: it takes how much was added
// from the first scrape to the last, and stretches that to nearly 5 minutes.
func rate(in []scrape, ago int, counter func(scrape) float64) float64 {
	if len(in) < 2 {
		return none
	}
	first, last := in[0], in[len(in)-1]
	added, covered := counter(last)-counter(first), first.at-last.at
	between := covered / float64(len(in)-1)
	toStart, toEnd := float64(ago)+5-first.at, last.at-float64(ago)
	if toStart >= between*1.1 {
		toStart = between / 2
	}
	if toEnd >= between*1.1 {
		toEnd = between / 2
	}
	if added > 0 { // a counter cannot have been below 0
		toStart = min(toStart, covered*counter(first)/added)
	}
	return added * (covered + toStart + toEnd) / covered / window.Seconds()
}

// answers returns the made-up answers by the name of the query, for each minute.
func (s shop) answers(phase float64) map[string]func(int) float64 {
	all := s.scrapes(phase)
	requests := func(ago int) float64 {
		return rate(inWindow(all, ago), ago, func(s scrape) float64 { return s.requests })
	}
	return map[string]func(int) float64{
		qCoverage: func(ago int) float64 {
			if n := len(inWindow(all, ago)); n > 0 {
				return float64(n)
			}
			return none
		},
		qRequests: requests,
		qErrorShare: func(ago int) float64 {
			if requests(ago) == none {
				return none
			}
			return rate(inWindow(all, ago), ago, func(s scrape) float64 { return s.bad }) / requests(ago)
		},
	}
}

// lies reports whether the true start is between the two times.
func lies(s *incident.Span, start float64) bool {
	at := until.Add(-time.Duration(start * float64(time.Minute)))
	return !at.Before(s.After) && !at.After(s.By)
}

func TestOnset(t *testing.T) {
	tests := []struct {
		name    string
		shop    shop
		metric  string
		start   float64 // the true one, if it can be known
		widest  time.Duration
		unknown incident.UnknownOnset
		nothing bool // there is no onset at all
	}{
		{name: "sudden jump", shop: shop{share: jump(20.3, 0.02, 0.4)}, start: 20.3, widest: 13 * time.Minute},
		{name: "jump from zero", shop: shop{share: jump(20.3, 0, 0.4)}, start: 20.3, widest: 13 * time.Minute},
		{name: "every request fails", shop: shop{share: jump(20.3, 0, 1)}, start: 20.3, widest: 13 * time.Minute},
		{name: "slow rise", shop: shop{share: rise(50.7, 30, 0.02, 0.4)}, start: 50.7, widest: 55 * time.Minute},
		{
			name: "drop", shop: shop{share: jump(0, 0, 0), perMinute: jump(33.4, 26, 5)},
			metric: incident.MetricRequests, start: 33.4, widest: 13 * time.Minute,
		},
		// Long after the start, "usual" goes up to 40% too, so the number is not
		// outside of it. The start is still found, because it is compared with
		// what came before.
		{name: "usual has the fault too", shop: shop{share: jump(70.2, 0.02, 0.4)}, start: 70.2, widest: 13 * time.Minute},
		{name: "one odd minute long ago", shop: shop{share: during(61, 60, 0.02, 1)}, nothing: true},
		{name: "one odd minute just now", shop: shop{share: during(3, 2, 0.02, 1)}, unknown: incident.OnsetTooRecent},
		{name: "back to normal", shop: shop{share: during(50, 20, 0.02, 0.4)}, nothing: true},
		{name: "nothing happened", shop: shop{share: jump(0, 0.02, 0.02)}, nothing: true},
		{name: "began before we looked", shop: shop{share: jump(200, 0.02, 0.4)}, unknown: incident.OnsetEarlier},
		{name: "rising since before we looked", shop: shop{share: rise(200, 200, 0.02, 0.4)}, unknown: incident.OnsetEarlier},
		{name: "in and out", shop: shop{share: func(ago float64) float64 {
			return during(30, 24, 0.02, 0.4)(ago) + during(8, 0, 0, 0.4)(ago)*during(4, 3, 1, 0)(ago)
		}}, nothing: true},
		{name: "gap at the start", shop: shop{share: jump(25, 0.02, 0.4), stopped: func(ago float64) bool { return ago < 30 && ago > 20 }}, unknown: incident.OnsetGap},
		{name: "gap after the start", shop: shop{share: jump(14, 0.02, 0.4), stopped: func(ago float64) bool { return ago < 10 && ago > 6 }}, unknown: incident.OnsetGap},
		{name: "gap long before", shop: shop{share: jump(20.3, 0.02, 0.4), stopped: func(ago float64) bool { return ago < 90 && ago > 70 }}, start: 20.3, widest: 13 * time.Minute},
		{name: "Prometheus started in the middle", shop: shop{share: jump(25, 0.02, 0.4), stopped: func(ago float64) bool { return ago > 50 }}, unknown: incident.OnsetTooFew},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.shop.perMinute == nil {
				tt.shop.perMinute = steady
			}
			if tt.shop.stopped == nil {
				tt.shop.stopped = never
			}
			if tt.metric == "" {
				tt.metric = incident.MetricErrorShare
			}
			tt.shop.hours = 25
			f := newFake(t, "checkout")
			f.minute = tt.shop.answers(0.1)
			m := one(t, mustCollect(t, f), tt.metric)
			switch o := m.Onset; {
			case tt.nothing:
				if o != nil {
					t.Errorf("got %+v, want no onset", *o)
				}
			case o == nil:
				t.Fatalf("no onset; now %s, usual %s", text(m.Now), usualText(m.Usual))
			case o.Unknown != tt.unknown:
				t.Errorf("unknown = %q, want %q", o.Unknown, tt.unknown)
			case tt.unknown == "" && (!lies(o.Between, tt.start) || o.Between.By.Sub(o.Between.After) > tt.widest):
				t.Errorf("between %s and %s; it began %.1f minutes before %s", o.Between.After, o.Between.By, tt.start, until)
			}
		})
	}
}

// If a number clearly changed but nobody knows when, the range before the change is
// still there, with how many values it comes from.
func TestRangeBeforeWithoutATime(t *testing.T) {
	zero := jump(0, 0, 0)
	for _, tt := range []struct {
		name    string
		window  time.Duration
		shop    shop
		metric  string
		unknown incident.UnknownOnset // empty: a time, or no onset at all
		values  int                   // before the change; 0 if there is no range
		lowest  float64               // about
		highest float64
	}{
		{"most of usual is the fault", time.Hour, shop{share: jump(41, 0, 0.5)}, incident.MetricErrorShare, incident.OnsetTooFew, 3, 0, 0},
		{"a little of it is", time.Hour, shop{share: jump(12, 0, 0.5)}, incident.MetricErrorShare, "", 0, 0, 0},
		{"healthy", time.Hour, shop{share: jump(0, 0.02, 0.02)}, incident.MetricErrorShare, "", 0, 0, 0},
		{"it dropped", time.Hour, shop{share: zero, perMinute: jump(41, 26, 5)}, incident.MetricRequests, incident.OnsetTooFew, 3, 26.0 / 60, 26.0 / 60},
		{"repaired", time.Hour, shop{share: jump(41, 0.5, 0)}, incident.MetricErrorShare, incident.OnsetTooFew, 3, 0.5, 0.5},
		// The first value is 58 minutes ago, and none of the 3 before the change is a
		// multiple of 5 minutes ago. They still are one value, and not none.
		{"a window of 63 minutes", 63 * time.Minute, shop{share: jump(56, 0, 0.5)}, incident.MetricErrorShare, incident.OnsetTooFew, 1, 0, 0},
		{"long ago", 6 * time.Hour, shop{share: jump(180.5, 0, 0.5)}, incident.MetricErrorShare, incident.OnsetEarlier, 35, 0, 0},
		{"gap", 2 * time.Hour, shop{share: jump(25, 0, 0.5), stopped: func(ago float64) bool { return ago < 30 && ago > 20 }},
			incident.MetricErrorShare, incident.OnsetGap, 18, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.shop.perMinute == nil {
				tt.shop.perMinute = steady
			}
			if tt.shop.stopped == nil {
				tt.shop.stopped = never
			}
			tt.shop.hours = 25
			f := newFake(t, "checkout")
			f.window, f.minute = tt.window, tt.shop.answers(0.1)
			m := one(t, mustCollect(t, f), tt.metric)
			o := m.Onset
			if tt.unknown == "" {
				if o != nil && (o.Unknown != "" || o.BeforeValues != 0) {
					t.Errorf("got %+v, want a time or nothing", *o)
				}
				return
			}
			if o == nil || o.Unknown != tt.unknown || o.Before == nil {
				t.Fatalf("got %+v, want %q and a range", o, tt.unknown)
			}
			near := func(a, b float64) bool { return math.Abs(a-b) < 0.001 }
			if o.BeforeValues != tt.values || !near(o.Before.Lowest, tt.lowest) || !near(o.Before.Highest, tt.highest) {
				t.Errorf("got %+v from %d values, want %v to %v from %d", *o.Before, o.BeforeValues, tt.lowest, tt.highest, tt.values)
			}
			// What the reason says is true: some usual values are from after it.
			if m.UsualIsMixed() && m.Earlier <= o.BeforeValues {
				t.Errorf("%d earlier values and %d before the change, so none is from after it", m.Earlier, o.BeforeValues)
			}
		})
	}
}

// Without noise, the true start must always lie between the two times, wherever it
// is, and however slowly the number rises.
func TestOnsetIsAlwaysBetween(t *testing.T) {
	for _, length := range []float64{0.01, 3, 10, 25} { // minutes
		for start := length + 12; start < 100; start += 7.3 {
			f := newFake(t, "checkout")
			f.window = 4 * time.Hour
			f.minute = shop{perMinute: steady, share: rise(start, length, 0.02, 0.4), stopped: never, hours: 5}.answers(math.Mod(start, 0.25))
			o := one(t, mustCollect(t, f), incident.MetricErrorShare).Onset
			if o == nil || o.Between == nil || !lies(o.Between, start) {
				t.Errorf("it rose for %v minutes from %.1f minutes ago; got %+v", length, start, o)
			}
		}
	}
}

// The values for every minute are what an onset rests on, so they must be in Raw.
func TestOnsetRaw(t *testing.T) {
	f := newFake(t, "checkout")
	f.minute = shop{perMinute: steady, share: jump(20, 0, 0.4), stopped: never, hours: 25}.answers(0)
	for _, e := range only(mustCollect(t, f), incident.MetricErrorShare) {
		var raw map[string]struct{ Values [][2]any }
		if err := json.Unmarshal(e.Raw, &raw); err != nil {
			t.Fatal(err)
		}
		if n := len(raw[qErrorShare+byMinute].Values); n != 121 || !strings.Contains(e.Query, "every 1m0s") {
			t.Errorf("%d values for every minute, want 121; asked %s", n, e.Query)
		}
	}
}

// The same with noise, as on a real day. A time that is given must be right in at
// least 95% of the runs of every case, also for a faint fault. The random numbers
// are the same every time, so this test gives the same result every time.
func TestOnsetWithNoise(t *testing.T) {
	const runs = 60
	tests := []struct {
		name        string
		share       func(start float64) func(float64) float64
		traffic     func(start float64) func(float64) float64 // nil: steady
		least, most int                                       // how many of the runs give a time
	}{
		{name: "no fault", share: func(float64) func(float64) float64 { return jump(0, 0.02, 0.02) }, least: 0, most: 1},
		{name: "clear", share: func(start float64) func(float64) float64 { return jump(start, 0.02, 0.4) }, least: 58, most: runs},
		{name: "clear, from zero", share: func(start float64) func(float64) float64 { return jump(start, 0, 0.3) }, least: 58, most: runs},
		{name: "weak", share: func(start float64) func(float64) float64 { return jump(start, 0.02, 0.2) }, least: 20, most: 59},
		{name: "faint", share: func(start float64) func(float64) float64 { return jump(start, 0.02, 0.08) }, least: 0, most: 5},
		{name: "faint, from zero", share: func(start float64) func(float64) float64 { return jump(start, 0, 0.08) }, least: 5, most: 50},
		{name: "slow", share: func(start float64) func(float64) float64 { return rise(start, 15, 0.02, 0.4) }, least: 55, most: runs},
		{
			name: "less traffic", share: func(float64) func(float64) float64 { return jump(0, 0, 0) },
			traffic: func(start float64) func(float64) float64 { return jump(start, 26, 8) }, least: 57, most: runs,
		},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewPCG(13, uint64(i)))
			given, right := 0, 0
			for range runs {
				start := 15 + 60*random.Float64()
				s := shop{perMinute: steady, share: tt.share(start), stopped: never, random: random, hours: 7}
				metric := incident.MetricErrorShare
				if tt.traffic != nil {
					s.perMinute, metric = tt.traffic(start), incident.MetricRequests
				}
				f := newFake(t, "checkout")
				f.window = 6 * time.Hour
				f.minute = s.answers(random.Float64() / 4)
				if o := one(t, mustCollect(t, f), metric).Onset; o != nil && o.Between != nil {
					given++
					if lies(o.Between, start) {
						right++
					}
				}
			}
			t.Logf("%d runs: a time in %d, and right in %d", runs, given, right)
			if given < tt.least || given > tt.most {
				t.Errorf("a time in %d of %d runs, want %d to %d", given, runs, tt.least, tt.most)
			}
			if tt.name != "no fault" && float64(right) < 0.95*float64(given) {
				t.Errorf("only %d of %d times are right", right, given)
			}
		})
	}
}
