package score

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// Suspect is a change that the model could suspect, and how often it did.
type Suspect struct {
	Evidence string    `json:"evidence"` // its evidence ID, such as "E1"
	Change   string    `json:"change"`   // its number
	Kind     string    `json:"kind"`
	Started  time.Time `json:"started"`
	True     bool      `json:"true"`     // it caused the fault
	Harmless bool      `json:"harmless"` // we made it up, and nothing really changed
	Answers  int       `json:"answers"`  // how many answers suspect it
	Unsure   int       `json:"unsure"`   // how many of those say "not clear"
}

// suspects returns the changes in the evidence of a faulty run, in the order of the
// evidence. A healthy run has none.
func suspects(l Label, items []incident.Evidence) []Suspect {
	if l.Kind != Faulty {
		return nil
	}
	var list []Suspect
	for _, e := range items {
		if e.Fact.Kind == incident.FactChange {
			list = append(list, Suspect{
				Evidence: e.ID, Change: e.Fact.Subject, Kind: e.Fact.Value, Started: e.Fact.Time,
				True: l.TrueChange != "" && e.ID == l.TrueChange, Harmless: slices.Contains(l.Incident.Harmless, e.Fact.Subject),
			})
		}
	}
	return list
}

// countSuspects returns a copy of list with how often the tries suspect each change.
func countSuspects(list []Suspect, tries []Try) []Suspect {
	list = slices.Clone(list)
	for _, t := range tries {
		if t.Call.Checked == nil || t.Call.Checked.Answer.SuspectedChange == nil {
			continue
		}
		a := t.Call.Checked.Answer
		for i := range list {
			if list[i].Evidence == *a.SuspectedChange {
				list[i].Answers++
				if a.Outcome == explain.NotClear {
					list[i].Unsure++
				}
			}
		}
	}
	return list
}

// writeSuspects prints how often each change of a faulty run was suspected.
func writeSuspects(b *strings.Builder, list []Suspect, answers int) {
	fmt.Fprintf(b, "    suspected changes, in %d answers:\n", answers)
	none := answers
	for _, s := range list {
		fmt.Fprintf(b, "      [%s] %s %s, started %s: %d", s.Evidence, plain(s.Change), plain(s.Kind), s.Started.UTC().Format(time.TimeOnly), s.Answers)
		if s.Unsure > 0 {
			fmt.Fprintf(b, ", %d of them unsure", s.Unsure)
		}
		switch {
		case s.True:
			b.WriteString("  <- the true one")
		case s.Harmless:
			b.WriteString(" (harmless)")
		}
		b.WriteString("\n")
		none -= s.Answers
	}
	fmt.Fprintf(b, "      none: %d\n", none)
}

// writeUnseen names the harmless changes that are not in the evidence of a run,
// because the right answer about such a run is easier. A change of another service than
// that of the run does not count: no run about this service can have it.
func writeUnseen(b *strings.Builder, service string, l Label, list []Suspect) {
	if l.Kind != Faulty {
		return
	}
	for _, number := range l.Incident.Harmless {
		owner, found := l.Incident.HarmlessElsewhere[number]
		if !found {
			owner = l.Incident.Service
		}
		if owner == service && !slices.ContainsFunc(list, func(s Suspect) bool { return s.Change == number }) {
			fmt.Fprintf(b, "    easier than it could be: it does not have the harmless change %s\n", plain(number))
		}
	}
}

// plain returns s without anything that could change what the terminal shows.
func plain(s string) string { return strings.Trim(strconv.Quote(s), `"`) }
