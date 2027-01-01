package incident

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// Onset says when a number left the range it was in before. It never says why,
// or whether that is bad.
//
// It has either Between or Unknown, never both.
type Onset struct {
	// Between is null if the time is not known, and then Unknown says why.
	Between *Span        `json:"between"`
	Unknown UnknownOnset `json:"unknown"`
	// Before is the range the number left: every value before the start was in
	// it. It can be narrower than Metric.Usual, which also has the values since
	// the start.
	//
	// It is set if Between is. It can also be set if the number clearly changed
	// but nobody knows when. Runs saved before step 15 do not have it then.
	Before *Spread `json:"before"`
	// BeforeValues is how many values Before comes from, if Between is null. Only
	// those 5 minutes apart count, because the others overlap with them.
	BeforeValues int `json:"before_values,omitempty"`
}

// Span is a time that is known to lie between two others.
type Span struct {
	After time.Time `json:"after"`
	By    time.Time `json:"by"`
}

// Spread is the lowest and the highest of some values.
type Spread struct {
	Lowest  float64 `json:"lowest"`
	Highest float64 `json:"highest"`
}

// UnknownOnset says why it is not known when a number left its range.
type UnknownOnset string

// The reasons an onset can be unknown.
const (
	OnsetKnown     UnknownOnset = ""
	OnsetEarlier   UnknownOnset = "began_earlier"  // before the part we looked at minute by minute
	OnsetGap       UnknownOnset = "gap"            // values are missing where it may have started
	OnsetTooFew    UnknownOnset = "too_few_values" // before it, so the range before is not known
	OnsetTooRecent UnknownOnset = "too_recent"     // to tell it from one odd minute
	OnsetTooFaint  UnknownOnset = "too_faint"      // to tell it from chance
	OnsetInAndOut  UnknownOnset = "in_and_out"     // it left its range and came back, so there is no one start
)

// onsetMetrics are the numbers that can have an onset. A percentile is only known
// as two edges, and of the connections we only see those at the moment of a
// scrape, so neither says well when something changed.
var onsetMetrics = []string{
	MetricRequests, MetricErrorShare, MetricFailedCalls, MetricCallsReceived, MetricFailedTransactions,
}

// UsualIsMixed reports whether Usual has values from before and after a clear
// change, and nobody knows when that was. Then a number can be inside its usual
// range only because of the change itself. It does not say which side is the good
// one: a repair is a change too.
//
// If the time of the change is known, or hidden by a gap, this is false, although
// Usual can have values from after it then too.
func (m *Metric) UsualIsMixed() bool {
	return m.Usual != nil && m.Onset != nil && (m.Onset.Unknown == OnsetTooFew || m.Onset.Unknown == OnsetEarlier)
}

// HasOnset reports whether we work out when this number left its range.
func HasOnset(metric string) bool { return slices.Contains(onsetMetrics, metric) }

// checkOnset returns an error if the onset, or the time of the first
// event, contradicts itself or the number. at is
// the time of the fact. Runs saved before there were onsets have none.
func (m *Metric) checkOnset(name string, at time.Time) error {
	o, first := m.Onset, m.FirstCounted
	if o == nil && first == nil {
		return nil
	}
	if !HasOnset(name) {
		return errors.New("this number cannot have an onset")
	}
	if m.Now == nil {
		return errors.New("an onset, but no number now")
	}
	if first != nil {
		if err := first.check(at); err != nil {
			return fmt.Errorf("when it was first counted: %w", err)
		}
		if m.Now.From == 0 || (o != nil && o.Before != nil && o.Before.Highest > 0) {
			return errors.New("it was first counted, but is 0 now or was not 0 before")
		}
	}
	if o == nil {
		return nil
	}
	if (o.Between == nil) != (o.Unknown != OnsetKnown) || (o.Between != nil && o.Before == nil) {
		return fmt.Errorf("an onset must have either its times and the range before, or a reason why not, but the reason is %q", o.Unknown)
	}
	switch o.Unknown {
	case OnsetKnown, OnsetEarlier, OnsetGap, OnsetTooFew, OnsetTooRecent, OnsetTooFaint, OnsetInAndOut:
	default:
		return fmt.Errorf("unknown reason %q for an onset", o.Unknown)
	}
	if o.Between != nil {
		if err := o.Between.check(at); err != nil {
			return fmt.Errorf("its onset: %w", err)
		}
	}
	if err := o.checkBeforeValues(); err != nil {
		return err
	}
	if o.Before == nil {
		return nil
	}
	if o.Before.Lowest < 0 || o.Before.Highest < o.Before.Lowest {
		return errors.New("the range before its onset is below zero or the wrong way round")
	}
	if now := m.Now.From; now >= o.Before.Lowest && now <= o.Before.Highest {
		return errors.New("it has an onset, but is in the range from before it now")
	}
	return nil
}

// checkBeforeValues returns an error if the number of values before the change does
// not fit the rest.
func (o *Onset) checkBeforeValues() error {
	n := o.BeforeValues
	if (n != 0) != (o.Between == nil && o.Before != nil) {
		return fmt.Errorf("%d values before its onset; only a range without a time needs them", n)
	}
	if n == 0 {
		return nil
	}
	switch o.Unknown {
	case OnsetTooFew:
		if n < 0 || n >= MinEarlier {
			return fmt.Errorf("%d values before its onset are not too few", n)
		}
	case OnsetEarlier, OnsetGap:
		if n < MinEarlier {
			return fmt.Errorf("%d values before its onset are too few", n)
		}
	default:
		return fmt.Errorf("a range before its onset, but the reason %q does not mean a clear change", o.Unknown)
	}
	return nil
}

func (s Span) check(at time.Time) error {
	if s.After.IsZero() || !s.After.Before(s.By) || s.By.After(at) {
		return fmt.Errorf("%s to %s is not a time before %s", s.After.Format(time.RFC3339), s.By.Format(time.RFC3339), at.Format(time.RFC3339))
	}
	return nil
}
