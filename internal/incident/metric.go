package incident

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// The values a state fact can have. If a service has pods, there is one fact for
// each of them, and none about older pods. If it has none, there is one fact, for
// the pod that was seen last.
const (
	StateAnswering    = "answering"
	StateNotAnswering = "not answering" // the pod exists, but Prometheus gets no numbers from it
	StateGone         = "gone"          // the service has no pod now, but had one in the last 7 days
)

// State holds the times that belong to a state fact.
//
// If the pod is there now, LastSeen is simply Fact.Time, and if it answers now,
// so is LastAnswered.
//
// Older times are not exact. Looking at every answer of 7 days would be slow, so
// Prometheus checks only once a minute whether there was a pod and whether it
// answered. The real time can be a little over a minute later than LastSeen or
// LastAnswered says. So do not show their seconds. Without them, what is shown can
// be almost 2 minutes early.
//
// If Prometheus itself was stopped, LastAnswered can also be too late, by up to 5
// minutes: for that long, Prometheus goes on using the last value it has.
type State struct {
	LastSeen     time.Time  `json:"last_seen"`
	LastAnswered *time.Time `json:"last_answered"` // null if not in the last 7 days
}

// The numbers a metric fact can be about. They go in Fact.Subject.
const (
	MetricRequests           = "requests_per_second"
	MetricErrorShare         = "error_share"             // of the answers, how many were 5xx: from 0 to 1
	MetricDuration           = "p95_duration"            // 95% of requests were at least this fast
	MetricFailedCalls        = "failed_calls_per_second" // calls the service made
	MetricCallsReceived      = "calls_received_per_second"
	MetricFailedTransactions = "failed_transactions_per_second"
	MetricConnections        = "database_connections" // the most in use at once in one pod
)

// metricUnits has the unit of every number. A number that is not here is unknown.
var metricUnits = map[string]string{
	MetricRequests:           "per_second",
	MetricErrorShare:         "share",
	MetricDuration:           "seconds",
	MetricFailedCalls:        "per_second",
	MetricCallsReceived:      "per_second",
	MetricFailedTransactions: "per_second",
	MetricConnections:        "connections",
}

// UnitOf returns the unit of one of the numbers above.
func UnitOf(metric string) string { return metricUnits[metric] }

// MetricWindow is how long "now" is, and every earlier value too.
const MetricWindow = 5 * time.Minute

// MinEarlier is how many earlier values it takes to say what is usual.
const MinEarlier = 6

// MinRequests is how many requests it takes to give a percentile.
const MinRequests = 20

// Missing says why there is no number for now.
type Missing string

// The reasons a number can be missing.
const (
	NotMissing     Missing = ""
	MissingSilent  Missing = "silent"           // whoever counts it does not answer Prometheus
	MissingGone    Missing = "gone"             // whoever counts it has no pod
	NoRequests     Missing = "no_requests"      // so there is no share or percentile
	TooFewRequests Missing = "too_few_requests" // for a percentile
	NoData         Missing = "no_data"          // it answers, but does not have this number now
)

// Metric is one number: what it is now, and what it usually is.
type Metric struct {
	Of   Of     `json:"of"`
	Unit string `json:"unit"`
	// Now is null if there is no number, and then Missing says why. A missing
	// number is never sent as 0.
	Now     *Range  `json:"now"`
	Missing Missing `json:"missing"`
	// Usual is null if there are fewer than MinEarlier earlier values.
	Usual   *Usual `json:"usual"`
	Earlier int    `json:"earlier"` // how many earlier values there are

	Requests *int64   `json:"requests,omitempty"` // for a percentile: how many requests are behind Now
	Limit    *float64 `json:"limit,omitempty"`    // for connections: the most a pod can use

	// Onset says when the number left the range it was in before. It is left out
	// if nothing shows that it did, and in runs saved before there were onsets.
	Onset *Onset `json:"onset,omitempty"`
	// FirstCounted is set if every value was 0 before the present ones: the two
	// scrapes that the first event was counted between. If a new pod already had
	// some at its first scrape, After is the start of its process. It is much more
	// exact than Onset. What is behind it can have begun a little earlier, because it takes a
	// while until something is counted.
	FirstCounted *Span `json:"first_counted,omitempty"`
}

// Of says what exactly was counted. Only the fields that make sense for the
// number are set. The service itself is in Fact.ServiceID.
type Of struct {
	Method  string `json:"method,omitempty"`
	Route   string `json:"route,omitempty"`
	Target  string `json:"target,omitempty"`  // the service that was called
	Caller  string `json:"caller,omitempty"`  // the service that called, and counted it
	Outcome string `json:"outcome,omitempty"` // how it ended, in the shop's own words
}

// Range is a number that is known to lie between two others. If it is known
// exactly, From and To are the same.
//
// Percentiles are not known exactly: Prometheus only knows how many requests
// fell between two edges. The number is then more than From, and at most To.
type Range struct {
	From float64  `json:"from"`
	To   *float64 `json:"to"` // null: more than From, and nobody knows how much
}

// Exactly returns the Range of a number that is known exactly.
func Exactly(v float64) Range { return Range{From: v, To: &v} }

// UnmarshalJSON refuses a Range without a "to", which would otherwise look the
// same as one where it is null.
func (r *Range) UnmarshalJSON(data []byte) error {
	var sent struct {
		From *float64        `json:"from"`
		To   json.RawMessage `json:"to"`
	}
	if err := json.Unmarshal(data, &sent); err != nil {
		return err
	}
	if sent.From == nil || sent.To == nil {
		return errors.New(`a range needs both "from" and "to"`)
	}
	r.From = *sent.From
	return json.Unmarshal(sent.To, &r.To)
}

// Usual describes the earlier values.
type Usual struct {
	Median  Range `json:"median"` // the middle one; if there are two, the lower
	Lowest  Range `json:"lowest"`
	Highest Range `json:"highest"`
}

// Check returns an error if a state, metric or log fact contradicts itself, or if a
// fact of another kind has their fields.
func (f Fact) Check() error {
	if (f.State != nil) != (f.Kind == FactState) {
		return fmt.Errorf(`a fact of kind %q, and "state" is set: %v`, f.Kind, f.State != nil)
	}
	if (f.Metric != nil) != (f.Kind == FactMetric) {
		return fmt.Errorf(`a fact of kind %q, and "metric" is set: %v`, f.Kind, f.Metric != nil)
	}
	if (f.Log != nil) != (f.Kind == FactLog) {
		return fmt.Errorf(`a fact of kind %q, and "log" is set: %v`, f.Kind, f.Log != nil)
	}
	switch f.Kind {
	case FactState:
		return f.checkState()
	case FactLog:
		return f.checkLog()
	case FactMetric:
		if err := f.Metric.check(f.Subject, f.Time); err != nil {
			return fmt.Errorf("%s: %w", f.Subject, err)
		}
	}
	return nil
}

func (f Fact) checkState() error {
	switch {
	case f.Subject == "":
		return errors.New("a state without a pod")
	case !slices.Contains([]string{StateAnswering, StateNotAnswering, StateGone}, f.Value):
		return fmt.Errorf("unknown state %q", f.Value)
	case f.State.LastSeen.IsZero():
		return errors.New("a state without the time the pod was last seen")
	case f.Value == StateAnswering && f.State.LastAnswered == nil:
		return errors.New("the pod is answering, but has never answered")
	}
	return nil
}

func (m *Metric) check(name string, at time.Time) error {
	unit, known := metricUnits[name]
	if !known {
		return errors.New("unknown number")
	}
	if m.Unit != unit {
		return fmt.Errorf("its unit is %q, not %q", m.Unit, unit)
	}
	if err := m.Of.check(name); err != nil {
		return err
	}

	if (m.Now == nil) != (m.Missing != NotMissing) {
		return fmt.Errorf("it must have either a number or a reason why not, but the reason is %q", m.Missing)
	}
	switch m.Missing {
	case NotMissing, MissingSilent, MissingGone, NoRequests, TooFewRequests, NoData:
	default:
		return fmt.Errorf("unknown reason %q", m.Missing)
	}
	if (m.Usual == nil) != (m.Earlier < MinEarlier) {
		return fmt.Errorf("it has %d earlier values; a usual value needs %d", m.Earlier, MinEarlier)
	}

	var ranges []Range
	if m.Now != nil {
		ranges = append(ranges, *m.Now)
	}
	if u := m.Usual; u != nil {
		ranges = append(ranges, u.Lowest, u.Median, u.Highest)
		if u.Lowest.From > u.Median.From || u.Median.From > u.Highest.From {
			return errors.New("its usual values are not in order")
		}
	}
	for _, r := range ranges {
		switch {
		case r.From < 0 || (r.To != nil && *r.To < r.From):
			return errors.New("a range that is below zero or the wrong way round")
		case name != MetricDuration && (r.To == nil || *r.To != r.From):
			return errors.New("only a percentile can be a range")
		case name == MetricErrorShare && r.From > 1:
			return errors.New("a share of more than 1")
		}
	}

	counted := name == MetricDuration && (m.Now != nil || m.Missing == TooFewRequests)
	if (m.Requests != nil) != counted {
		return errors.New("a percentile, and only that, must say how many requests are behind it")
	}
	if counted && (*m.Requests < MinRequests) != (m.Missing == TooFewRequests) {
		return fmt.Errorf("%d requests; a percentile needs %d", *m.Requests, MinRequests)
	}
	if (m.Limit != nil) != (name == MetricConnections) {
		return errors.New("connections, and only those, must have a limit")
	}
	return m.checkOnset(name, at)
}

// check returns an error unless exactly the fields that belong to the number
// are set.
func (o Of) check(name string) error {
	var want []string
	switch name {
	case MetricRequests, MetricErrorShare, MetricDuration:
		want = []string{"method", "route"}
	case MetricFailedCalls:
		want = []string{"target", "outcome"}
	case MetricCallsReceived:
		want = []string{"caller", "outcome"}
	case MetricFailedTransactions:
		want = []string{"outcome"}
	}
	for field, value := range map[string]string{
		"method": o.Method, "route": o.Route, "target": o.Target, "caller": o.Caller, "outcome": o.Outcome,
	} {
		if (value != "") != slices.Contains(want, field) {
			return fmt.Errorf("%s is %q, but it needs %v and nothing else", field, value, want)
		}
	}
	return nil
}
