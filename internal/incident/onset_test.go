package incident

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var noon = time.Date(2020, time.March, 1, 12, 0, 0, 0, time.UTC)

// risen is a number that left its range some minutes ago.
func risen() Fact {
	f := number(MetricFailedCalls, Of{Target: "payments", Outcome: "timed out"}, 0.4)
	f.Time = noon
	f.Metric.Onset = &Onset{
		Between: &Span{After: noon.Add(-20 * time.Minute), By: noon.Add(-10 * time.Minute)},
		Before:  &Spread{Lowest: 0, Highest: 0.1},
	}
	return f
}

// before is an onset without a time, but with a range from n values.
func before(reason UnknownOnset, n int) *Onset {
	return &Onset{Unknown: reason, Before: &Spread{Lowest: 0, Highest: 0.1}, BeforeValues: n}
}

func TestUsualIsMixed(t *testing.T) {
	usual := Exactly(0.3)
	for reason, want := range map[UnknownOnset]bool{
		OnsetTooFew: true, OnsetEarlier: true,
		OnsetKnown: false, OnsetGap: false, OnsetTooRecent: false, OnsetTooFaint: false, OnsetInAndOut: false,
	} {
		m := Metric{Usual: &Usual{usual, usual, usual}, Onset: &Onset{Unknown: reason}}
		if got := m.UsualIsMixed(); got != want {
			t.Errorf("%q: %v, want %v", reason, got, want)
		}
		if m.Usual = nil; m.UsualIsMixed() {
			t.Errorf("%q: mixed, but there is no usual", reason)
		}
	}
	if (&Metric{Usual: &Usual{usual, usual, usual}}).UsualIsMixed() {
		t.Error("mixed, but nothing changed")
	}
}

func TestOnsetCheck(t *testing.T) {
	tests := []struct {
		name    string
		edit    func(*Fact)
		wantErr string // empty if it is fine
	}{
		{"known", func(*Fact) {}, ""},
		{"none, as in an old run", func(f *Fact) { f.Metric.Onset = nil }, ""},
		{"not known", func(f *Fact) { f.Metric.Onset = &Onset{Unknown: OnsetGap} }, ""},
		{"few before", func(f *Fact) { f.Metric.Onset = before(OnsetTooFew, 1) }, ""},
		{"long ago", func(f *Fact) { f.Metric.Onset = before(OnsetEarlier, 6) }, ""},
		{"hidden by a gap", func(f *Fact) { f.Metric.Onset = before(OnsetGap, 6) }, ""},
		{"a range from no values", func(f *Fact) { f.Metric.Onset = before(OnsetTooFew, 0) }, "0 values"},
		{"a range from less than none", func(f *Fact) { f.Metric.Onset = before(OnsetTooFew, -1) }, "-1 values"},
		{"values without a range", func(f *Fact) { f.Metric.Onset = &Onset{Unknown: OnsetTooFew, BeforeValues: 3} }, "3 values"},
		{"values and times", func(f *Fact) { f.Metric.Onset.BeforeValues = 6 }, "6 values"},
		{"few, but enough", func(f *Fact) { f.Metric.Onset = before(OnsetTooFew, 6) }, "not too few"},
		{"long ago, but few", func(f *Fact) { f.Metric.Onset = before(OnsetEarlier, 5) }, "too few"},
		{"a range without a clear change", func(f *Fact) { f.Metric.Onset = before(OnsetTooFaint, 6) }, "clear change"},
		{"in the range, and no times", func(f *Fact) {
			f.Metric.Onset = before(OnsetTooFew, 3)
			f.Metric.Onset.Before.Highest = 0.4
		}, "in the range from before"},
		{"it fell", func(f *Fact) { f.Metric.Onset.Before = &Spread{Lowest: 0.5, Highest: 0.6} }, ""},
		{"until now", func(f *Fact) { f.Metric.Onset.Between.By = noon }, ""},
		{"empty", func(f *Fact) { f.Metric.Onset = &Onset{} }, "either"},
		{"times and a reason", func(f *Fact) { f.Metric.Onset.Unknown = OnsetGap }, "either"},
		{"no range before", func(f *Fact) { f.Metric.Onset.Before = nil }, "either"},
		{"strange reason", func(f *Fact) { f.Metric.Onset = &Onset{Unknown: "release"} }, "unknown reason"},
		{"wrong way round", func(f *Fact) { f.Metric.Onset.Between.After = noon }, "not a time before"},
		{"one time, not two", func(f *Fact) { f.Metric.Onset.Between.After = f.Metric.Onset.Between.By }, "not a time before"},
		{"one time missing", func(f *Fact) { f.Metric.Onset.Between.After = time.Time{} }, "not a time before"},
		{"after the fact", func(f *Fact) { f.Metric.Onset.Between.By = noon.Add(time.Second) }, "not a time before"},
		{"range the wrong way round", func(f *Fact) { f.Metric.Onset.Before = &Spread{Lowest: 0.2, Highest: 0.1} }, "wrong way round"},
		{"still in the range", func(f *Fact) { f.Metric.Onset.Before.Highest = 0.4 }, "in the range from before"},
		{"no number now", func(f *Fact) { f.Metric.Now, f.Metric.Missing = nil, NoData }, "no number now"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := risen()
			tt.edit(&f)
			switch err := f.Check(); {
			case tt.wantErr == "" && err != nil:
				t.Error(err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("got %v, want an error with %q", err, tt.wantErr)
			}
		})
	}

	// When it was first counted has its own rules.
	first := func(edit func(*Metric)) error {
		f := risen()
		f.Metric.Onset, f.Metric.FirstCounted = nil, &Span{After: noon.Add(-15 * time.Second), By: noon}
		edit(f.Metric)
		return f.Check()
	}
	if err := first(func(*Metric) {}); err != nil {
		t.Error(err)
	}
	for name, edit := range map[string]func(*Metric){
		"it is 0 now":         func(m *Metric) { m.Now = ptr(Exactly(0)) },
		"it was not 0 before": func(m *Metric) { m.Onset = risen().Metric.Onset },
		"wrong way round":     func(m *Metric) { m.FirstCounted.After = noon.Add(time.Second) },
		"after the fact":      func(m *Metric) { m.FirstCounted.By = noon.Add(time.Second) },
		"no number now":       func(m *Metric) { m.Now, m.Missing = nil, NoData },
	} {
		if first(edit) == nil {
			t.Errorf("first counted, %s: no error", name)
		}
	}

	percentile := duration()
	percentile.Time, percentile.Metric.Onset = noon, risen().Metric.Onset
	if err := percentile.Check(); err == nil {
		t.Error("a percentile has an onset")
	}
}

func TestOnsetAsJSON(t *testing.T) {
	f := risen()
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	want := `"onset":{"between":{"after":"2020-03-01T11:40:00Z","by":"2020-03-01T11:50:00Z"},"unknown":"","before":{"lowest":0,"highest":0.1}}`
	if !strings.Contains(string(raw), want) {
		t.Errorf("got %s, want it to contain %s", raw, want)
	}
	f.Metric.Onset = nil
	if raw, err = json.Marshal(f); err != nil || strings.Contains(string(raw), "onset") {
		t.Errorf("without an onset: %s, %v", raw, err)
	}
}
