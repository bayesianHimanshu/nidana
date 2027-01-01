package brief

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// The collectors whose answers have a section of their own.
const (
	changesCollector = "changes"
	ownersCollector  = "owners"
	metricsCollector = "metrics"
	logsCollector    = "logs"
)

// Write prints the brief for run to w. savedTo is the folder the run was
// saved in, or empty if it could not be saved.
//
// "We looked and found nothing" and "we could not look" are always worded
// differently, so that a failure never reads like good news.
func Write(w io.Writer, run evidence.Run, items []incident.Evidence, savedTo string) error {
	var b strings.Builder

	fmt.Fprintf(&b, "Service: %s\n", clean(run.Service))
	fmt.Fprintf(&b, "Window:  %s to %s UTC (%s)\n", clock(run.Since), clock(run.Until), length(run.Until.Sub(run.Since)))
	if run.Interrupted {
		b.WriteString("\nINTERRUPTED: this run was stopped early, so it is incomplete.\n")
	}

	if run.ServiceUnknown {
		fmt.Fprintf(&b, "\nUnknown service: no collector that answered knows %q. Is the name right?\n", run.Service)
		writeGaps(&b, run.Gaps)
	} else {
		writeOwner(&b, run, items)
		writeMetrics(&b, run, items)
		writeLogs(&b, run, items)
		writeChanges(&b, run, items)
		// The sections above already show their own collector's gap.
		writeGaps(&b, slices.DeleteFunc(slices.Clone(run.Gaps), func(g incident.Gap) bool {
			return slices.Contains([]string{changesCollector, ownersCollector, metricsCollector, logsCollector}, g.Collector)
		}))
		b.WriteString("\nCause: not worked out yet. This brief only lists what was found.\n")
	}

	if savedTo == "" {
		b.WriteString("Saved: no, this run could not be saved\n")
	} else {
		fmt.Fprintf(&b, "Saved: %s\n", savedTo)
	}

	_, err := io.WriteString(w, b.String())
	return err
}

// writeOwner prints the team that owns the service.
func writeOwner(b *strings.Builder, run evidence.Run, items []incident.Evidence) {
	b.WriteString("\nOwner\n")
	owners := ofKind(items, incident.FactOwner)
	if len(owners) == 0 {
		fmt.Fprintf(b, "  %s\n", whyNone(run, ownersCollector, "the owner", "no owner set"))
		return
	}
	for _, e := range owners {
		contact := "no on-call contact set"
		if e.Fact.Value != "" {
			contact = "on call: " + clean(e.Fact.Value)
		}
		fmt.Fprintf(b, "  [%s] %s, %s\n", e.ID, clean(e.Fact.Subject), contact)
	}
}

// writeChanges prints the changes, newest first.
func writeChanges(b *strings.Builder, run evidence.Run, items []incident.Evidence) {
	b.WriteString("\nChanges, newest first\n")
	changes := ofKind(items, incident.FactChange)
	if len(changes) == 0 {
		fmt.Fprintf(b, "  %s\n", whyNone(run, changesCollector, "changes", "no changes found"))
		return
	}
	slices.SortStableFunc(changes, func(x, y incident.Evidence) int {
		return y.Fact.Time.Compare(x.Fact.Time)
	})
	for _, e := range changes {
		when := "started " + clock(e.Fact.Time) + " UTC, STILL IN PROGRESS"
		if e.Fact.End != nil {
			when = clock(e.Fact.Time) + " to " + clock(*e.Fact.End) + " UTC"
		}
		fmt.Fprintf(b, "  [%s] %s  %-7s  %s\n", e.ID, clean(e.Fact.Subject), clean(e.Fact.Value), when)
	}
}

// writeGaps prints one line for each gap.
func writeGaps(b *strings.Builder, gaps []incident.Gap) {
	if len(gaps) == 0 {
		return
	}
	b.WriteString("\nGaps\n")
	for _, g := range gaps {
		fmt.Fprintf(b, "  could not check %s, because: %s\n", clean(g.Collector), clean(g.Reason))
	}
}

// whyNone explains why there is nothing to show from a collector. It returns
// nothingFound only if the collector was asked and did answer.
func whyNone(run evidence.Run, collector, subject, nothingFound string) string {
	if !slices.Contains(run.Collectors, collector) {
		return fmt.Sprintf("%s: not checked, because no collector called %q was asked", subject, collector)
	}
	for _, g := range run.Gaps {
		if g.Collector == collector {
			return fmt.Sprintf("could not check %s, because: %s", subject, clean(g.Reason))
		}
	}
	return nothingFound
}

// ofKind returns the items of one kind, in a new slice.
func ofKind(items []incident.Evidence, kind incident.FactKind) []incident.Evidence {
	var out []incident.Evidence
	for _, e := range items {
		if e.Fact.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// clock writes a time in UTC, to the second.
func clock(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05")
}

// length writes a duration without needless zeros: "168h", not "168h0m0s".
func length(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// clean replaces characters that cannot be printed with spaces. The text comes
// from other systems, and control characters in it could add false lines to
// the brief or change what the terminal shows.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, s)
}
