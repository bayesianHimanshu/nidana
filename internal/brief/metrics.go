package brief

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// writeMetrics prints the state of the service and then its numbers. It only
// describes them. Whether a number is good or bad is not decided here.
func writeMetrics(b *strings.Builder, run evidence.Run, items []incident.Evidence) {
	states := ofKind(items, incident.FactState)
	if len(states) == 0 {
		b.WriteString("\nState and numbers\n")
		fmt.Fprintf(b, "  %s\n", whyNone(run, metricsCollector, "the state and numbers",
			"Prometheus has not seen this service in the 7 days before the end of the window"))
		return
	}
	fmt.Fprintf(b, "\nState at %s UTC\n", clock(states[0].Fact.Time))
	for _, e := range states {
		fmt.Fprintf(b, "  [%s] %s\n", e.ID, stateText(e.Fact))
	}

	numbers := ofKind(items, incident.FactMetric)
	most := 0
	for _, e := range numbers {
		most = max(most, e.Fact.Metric.Earlier)
	}
	fmt.Fprintf(b, "\nNumbers: the last %s, then usual (lowest to highest) from up to %d earlier values\n",
		length(incident.MetricWindow), most)

	// The numbers of one route stand together, under a title for that route.
	routes := pick(numbers, incident.MetricRequests, incident.MetricErrorShare, incident.MetricDuration)
	if len(routes) == 0 {
		writeNumbers(b, "Requests it answers", nil, most, "requests")
	}
	for len(routes) > 0 {
		of := routes[0].Fact.Metric.Of
		n := 1
		for n < len(routes) && routes[n].Fact.Metric.Of == of {
			n++
		}
		writeNumbers(b, "Requests it answers: "+clean(of.Method)+" "+clean(of.Route), routes[:n], most, "")
		routes = routes[n:]
	}
	writeNumbers(b, "Failed calls it makes, a second", pick(numbers, incident.MetricFailedCalls), most, "calls made by it")
	writeNumbers(b, "Calls made to it, a second, counted by the caller", pick(numbers, incident.MetricCallsReceived), most, "calls made to it")
	writeNumbers(b, "Database", pick(numbers, incident.MetricFailedTransactions, incident.MetricConnections), most, "database numbers")
}

func stateText(f incident.Fact) string {
	pod := clean(f.Subject)
	switch f.Value {
	case incident.StateAnswering:
		return pod + ": answering"
	case incident.StateNotAnswering:
		return pod + ": there, but not answering; " + lastAnswered(f)
	case incident.StateGone:
		return fmt.Sprintf("gone: no pod now; last seen %s as %s; %s", about(f.State.LastSeen, f.Time), pod, lastAnswered(f))
	}
	return pod + ": " + clean(f.Value) // not reached: internal/collect refuses other values
}

func lastAnswered(f incident.Fact) string {
	if f.State.LastAnswered == nil {
		return "no answer in the 7 days before"
	}
	return "last answered " + about(*f.State.LastAnswered, f.Time)
}

// about writes a time without its seconds, because incident.State does not know
// it that precisely. It leaves out the date if that is the same as now's.
func about(t, now time.Time) string {
	layout := "2006-01-02 15:04"
	if t.UTC().Format(time.DateOnly) == now.UTC().Format(time.DateOnly) {
		layout = "15:04"
	}
	return "about " + t.UTC().Format(layout) + " UTC"
}

// writeNumbers prints one group of numbers, in columns. If there are none, it
// says that Prometheus has no such numbers. most is the largest number of earlier
// values, which the title of the section mentions.
func writeNumbers(b *strings.Builder, title string, numbers []incident.Evidence, most int, what string) {
	fmt.Fprintf(b, "  %s\n", title)
	if len(numbers) == 0 {
		fmt.Fprintf(b, "    Prometheus has no %s in this window\n", what)
		return
	}
	// tabwriter makes a column of everything before each tab, wide enough for the
	// longest text in it.
	w := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	for len(numbers) > 0 {
		n := sameZeros(numbers)
		if n > 1 {
			writeZeros(w, numbers[:n])
		} else {
			e := numbers[0]
			_, _ = fmt.Fprintf(w, "    [%s] %s\t%s\t%s%s\n", e.ID, label(e.Fact), nowText(e.Fact), usualText(e.Fact.Metric, most), onsetText(e.Fact)+firstText(e.Fact))
		}
		numbers = numbers[n:]
	}
	_ = w.Flush() // writing to a strings.Builder cannot fail
}

// sameZeros returns how many numbers at the start of the list can share one line:
// they are about the same other service, all earlier values are exactly 0, and
// now is exactly 0 too, or missing for the same reason. It returns at least 1.
func sameZeros(numbers []incident.Evidence) int {
	first := numbers[0].Fact
	n := 0
	for _, e := range numbers {
		m := e.Fact.Metric
		if e.Fact.Subject != first.Subject || m.Of.Outcome == "" || m.Missing != first.Metric.Missing ||
			m.Of.Target != first.Metric.Of.Target || m.Of.Caller != first.Metric.Of.Caller ||
			(m.Now != nil && !isZero(*m.Now)) || m.Usual == nil || !isZero(m.Usual.Highest) {
			break
		}
		n++
	}
	return max(n, 1)
}

func writeZeros(w io.Writer, numbers []incident.Evidence) {
	first, last := numbers[0], numbers[len(numbers)-1]
	var outcomes []string
	for _, e := range numbers[1:] {
		outcomes = append(outcomes, clean(e.Fact.Metric.Of.Outcome))
	}
	now := "0 now and in all earlier values"
	if first.Fact.Metric.Now == nil {
		now = nowText(first.Fact) + "; 0 in all earlier values"
	}
	_, _ = fmt.Fprintf(w, "    [%s-%s] %s, %s: %s\n", first.ID, last.ID, label(first.Fact), strings.Join(outcomes, ", "), now)
}

func label(f incident.Fact) string {
	of := f.Metric.Of
	switch f.Subject {
	case incident.MetricRequests:
		return "requests a second"
	case incident.MetricErrorShare:
		return "5xx answers"
	case incident.MetricDuration:
		return "95th percentile"
	case incident.MetricFailedCalls:
		return "to " + clean(of.Target) + ", " + clean(of.Outcome)
	case incident.MetricCallsReceived:
		return "from " + clean(of.Caller) + ", " + clean(of.Outcome)
	case incident.MetricFailedTransactions:
		return "failed transactions a second, " + clean(of.Outcome)
	case incident.MetricConnections:
		return "most connections in use in a pod"
	}
	return clean(f.Subject) // not reached: internal/collect refuses other numbers
}

// nowText writes the number for the last 5 minutes, or why there is none.
func nowText(f incident.Fact) string {
	m := f.Metric
	who := clean(f.ServiceID)
	if m.Of.Caller != "" {
		who = clean(m.Of.Caller) // it counts these calls
	}
	switch m.Missing {
	case incident.MissingSilent:
		return "missing, because " + who + " is not answering"
	case incident.MissingGone:
		return "missing, because " + who + " is gone"
	case incident.NoRequests:
		return "no requests"
	case incident.TooFewRequests:
		return fmt.Sprintf("too few requests (%d) for a percentile", *m.Requests)
	case incident.NoData:
		return "missing, because Prometheus has no value for it now"
	}
	text := rangeText(*m.Now, m.Unit)
	if m.Limit != nil {
		text += " of " + valueText(*m.Limit, m.Unit)
	}
	if m.Requests != nil {
		text += fmt.Sprintf(" (%d requests)", *m.Requests)
	}
	return text
}

// usualText writes the earlier values. It mentions how many there are only if
// that is not what the title of the section says.
func usualText(m *incident.Metric, most int) string {
	if m.Usual == nil {
		return fmt.Sprintf("not enough history (%d earlier values, %d needed)", m.Earlier, incident.MinEarlier)
	}
	low, high := rangeText(m.Usual.Lowest, m.Unit), rangeText(m.Usual.Highest, m.Unit)
	same := m.Usual.Lowest.From == m.Usual.Highest.From // then To is the same too
	text := "usual " + rangeText(m.Usual.Median, m.Unit)
	switch {
	case same:
		text += " (always)"
	case m.Unit == incident.UnitOf(incident.MetricDuration):
		// These are ranges themselves, so "a to b to c to d" would be a riddle.
		text += " (lowest " + low + ", highest " + high + ")"
	default:
		text += " (" + low + " to " + high + ")"
	}
	if m.Earlier != most {
		text += fmt.Sprintf(", from %d values", m.Earlier)
	}
	if m.UsualIsMixed() {
		text += ", which includes values from after the change"
	}
	return text
}

// onsetText writes when the number left the range it was in before, or why nobody
// can tell. It is empty if there is nothing to say.
func onsetText(f incident.Fact) string {
	o := f.Metric.Onset
	if o == nil {
		return ""
	}
	unit := f.Metric.Unit
	if o.Between != nil {
		return fmt.Sprintf("; left its earlier range (%s) between %s", spreadText(*o.Before, unit), spanText(*o.Between, f.Time))
	}
	text := "; start not known: " + unknownText(o.Unknown)
	if o.Before != nil {
		values := "values"
		if o.BeforeValues == 1 {
			values = "value"
		}
		text += fmt.Sprintf("; before the change: %s, from %d %s", spreadText(*o.Before, unit), o.BeforeValues, values)
	}
	return text
}

func spreadText(s incident.Spread, unit string) string {
	if s.Highest == s.Lowest {
		return valueText(s.Lowest, unit)
	}
	return valueText(s.Lowest, unit) + " to " + valueText(s.Highest, unit)
}

// firstText writes when the first event was counted, with seconds: the two times
// are often only one scrape apart.
func firstText(f incident.Fact) string {
	first := f.Metric.FirstCounted
	if first == nil {
		return ""
	}
	return "; first counted between " + timesText(first.After, first.By, f.Time, ":05")
}

func unknownText(u incident.UnknownOnset) string {
	switch u {
	case incident.OnsetEarlier:
		return "it began before the part we looked at closely"
	case incident.OnsetGap:
		return "values are missing around it"
	case incident.OnsetTooFew:
		return "too few values before it"
	case incident.OnsetTooRecent:
		return "too recent to tell from one odd minute"
	case incident.OnsetTooFaint:
		return "too faint to tell"
	case incident.OnsetInAndOut:
		return "it went in and out of its range"
	}
	return clean(string(u)) // not reached: internal/collect refuses other reasons
}

// spanText writes two times in whole minutes. The first is rounded down and the
// second up, so what lies between the times also lies between what is shown.
func spanText(s incident.Span, now time.Time) string {
	after, by := s.After.UTC().Truncate(time.Minute), s.By.UTC().Truncate(time.Minute)
	if by.Before(s.By) {
		by = by.Add(time.Minute)
	}
	return timesText(after, by, now, "")
}

// timesText leaves out the date if both times are on the same day as now. seconds
// is added to the layout, and can be empty.
func timesText(after, by, now time.Time, seconds string) string {
	after, by = after.UTC(), by.UTC()
	layout := "15:04" + seconds
	if today := now.UTC().Format(time.DateOnly); after.Format(time.DateOnly) != today || by.Format(time.DateOnly) != today {
		layout = "2006-01-02 " + layout
	}
	return after.Format(layout) + " and " + by.Format(layout) + " UTC"
}

func rangeText(r incident.Range, unit string) string {
	switch {
	case r.To == nil:
		return "more than " + valueText(r.From, unit)
	case *r.To == r.From:
		return valueText(r.From, unit)
	case r.From == 0:
		return "up to " + valueText(*r.To, unit)
	}
	return valueText(r.From, unit) + " to " + valueText(*r.To, unit)
}

// valueText writes one number, rounded. But only a real 0 is ever written as 0,
// and only a real 1 as 100%: "0%" and "under 0.1%" can mean very different things.
func valueText(v float64, unit string) string {
	switch unit {
	case "share":
		switch {
		case v > 0 && v < 0.001:
			return "under 0.1%"
		case v > 0.999 && v < 1:
			return "over 99.9%"
		}
		return round(v*100, 1) + "%"
	case "seconds":
		switch {
		case v > 0 && v < 0.0001:
			return "under 0.1ms"
		case v < 1:
			return round(v*1000, 1) + "ms"
		}
		return round(v, 1) + "s"
	case "per_second":
		switch {
		case v > 0 && v < 0.001:
			return "under 0.001"
		case v < 0.1:
			return round(v, 3) // one call in 5 minutes is 0.003 a second
		}
		return round(v, 2)
	}
	return strconv.FormatFloat(v, 'g', -1, 64) // connections: whole numbers, so nothing to round
}

// round writes v with at most this many digits after the point, and without
// zeros at the end.
func round(v float64, digits int) string {
	p := math.Pow10(digits)
	return strconv.FormatFloat(math.Round(v*p)/p, 'f', -1, 64)
}

func isZero(r incident.Range) bool { return r.From == 0 && r.To != nil && *r.To == 0 }

// pick returns the numbers with one of these names, in the order they came in.
func pick(items []incident.Evidence, names ...string) []incident.Evidence {
	var out []incident.Evidence
	for _, e := range items {
		for _, name := range names {
			if e.Fact.Subject == name {
				out = append(out, e)
			}
		}
	}
	return out
}
