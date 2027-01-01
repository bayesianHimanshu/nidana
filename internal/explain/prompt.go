package explain

import (
	_ "embed" // needed for the //go:embed line below
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// maxPrompt is the longest prompt we send, in bytes. That is roughly 60,000
// tokens. The largest real runs so far need less than a tenth of it.
const maxPrompt = 200_000

//go:embed system.txt
var system string

// Prompt is what the model gets.
type Prompt struct {
	System string `json:"system"` // our rules; the same for every run
	User   string `json:"user"`   // the evidence
}

// input is the evidence as the model sees it.
type input struct {
	Service     string           `json:"service"`
	Window      window           `json:"window"`
	Interrupted bool             `json:"interrupted"`
	Collectors  []collector      `json:"collectors"`
	Facts       []map[string]any `json:"facts"`
}

type window struct {
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
}

type collector struct {
	Name     string `json:"name"`
	Answered bool   `json:"answered"`
	Reason   string `json:"reason,omitempty"` // why it could not answer
}

// NewPrompt writes the prompt for a run. It returns an error if there is nothing
// to ask about, or far too much.
func NewPrompt(run evidence.Run, items []incident.Evidence) (Prompt, error) {
	if run.ServiceUnknown {
		return Prompt{}, fmt.Errorf("no collector knew the service %q, so there is nothing to explain", run.Service)
	}
	if len(items) == 0 {
		return Prompt{}, errors.New("this run has no evidence, so there is nothing to explain")
	}

	in := input{
		Service:     run.Service,
		Window:      window{run.Since, run.Until},
		Interrupted: run.Interrupted,
	}
	for _, name := range run.Collectors {
		c := collector{Name: name, Answered: true}
		if i := slices.IndexFunc(run.Gaps, func(g incident.Gap) bool { return g.Collector == name }); i >= 0 {
			c.Answered, c.Reason = false, run.Gaps[i].Reason
		}
		in.Collectors = append(in.Collectors, c)
	}
	for _, e := range items {
		f, err := describe(e)
		if err != nil {
			return Prompt{}, fmt.Errorf("%s: %w", e.ID, err)
		}
		in.Facts = append(in.Facts, f)
	}

	// Marshal writes < and > inside strings as \u003c and \u003e. So no text from
	// the evidence can contain "</evidence>" and pretend to stand outside it.
	raw, err := json.Marshal(in)
	if err != nil {
		return Prompt{}, err
	}
	p := Prompt{System: strings.TrimSpace(system), User: "<evidence>\n" + string(raw) + "\n</evidence>"}
	if size := len(p.System) + len(p.User); size > maxPrompt {
		return Prompt{}, fmt.Errorf("the evidence is too large to send: the prompt would have %d bytes, and the limit is %d; investigate a shorter window", size, maxPrompt)
	}
	return p, nil
}

// describe returns what the model may know about one piece of evidence. Every
// field is named here, so nothing is sent by accident.
func describe(e incident.Evidence) (map[string]any, error) {
	f := map[string]any{"id": e.ID, "kind": e.Fact.Kind}
	switch e.Fact.Kind {
	case incident.FactChange:
		summary, commit, err := fromRecord(e.Raw)
		if err != nil {
			return nil, err
		}
		f["number"] = e.Fact.Subject
		f["type"] = e.Fact.Value
		f["started"] = e.Fact.Time
		f["finished"] = e.Fact.End
		f["summary"] = summary
		f["commit"] = commit
	case incident.FactOwner:
		// Not Fact.Value: that is how to reach the people on call, and the
		// model has no use for it.
		f["team"] = e.Fact.Subject
	case incident.FactState:
		f["pod"] = e.Fact.Subject
		f["state"] = e.Fact.Value
		f["at"] = e.Fact.Time
		f["last_seen"] = e.Fact.State.LastSeen
		f["last_answered"] = e.Fact.State.LastAnswered
	case incident.FactMetric:
		m := e.Fact.Metric
		f["metric"] = e.Fact.Subject
		f["at"] = e.Fact.Time
		f["of"] = m.Of
		f["unit"] = m.Unit
		f["now"] = m.Now
		f["usual"] = m.Usual
		if m.UsualIsMixed() {
			f["usual_problem"] = "includes_values_after_change"
			// A change that began long ago can have many good values before it. An
			// old run does not say which, so there the mixed numbers are all we have.
			if m.Onset.Unknown != incident.OnsetEarlier || m.Onset.Before != nil {
				f["usual"] = nil
			}
		}
		f["earlier_values"] = m.Earlier
		if m.Missing != incident.NotMissing {
			f["missing"] = m.Missing
		}
		if m.Requests != nil {
			f["requests"] = *m.Requests
		}
		if m.Limit != nil {
			f["limit"] = *m.Limit
		}
		if m.Onset != nil {
			f["onset"] = m.Onset
		}
		if m.FirstCounted != nil {
			f["first_counted"] = m.FirstCounted
		}
	case incident.FactLog:
		describeLog(e.Fact, f)
	default:
		return nil, fmt.Errorf("unknown kind of fact %q", e.Fact.Kind)
	}
	return f, nil
}

// describeLog adds what the model may know about a log to f.
func describeLog(fact incident.Fact, f map[string]any) {
	l := fact.Log
	f["log"] = fact.Value
	if fact.Value == incident.LogNoPod {
		f["looked_at"] = fact.Time
		return
	}
	f["pod"] = fact.Subject
	f["previous_container"] = l.Previous
	switch fact.Value {
	case incident.LogNotRead:
		f["looked_at"] = fact.Time
		f["reason"] = l.NotRead
		if l.Waiting != "" {
			f["waiting"] = l.Waiting
		}
	case incident.LogRead:
		f["covers"] = l.Covers
		f["lines"] = l.Lines
		if l.LeftOut != nil {
			f["left_out"] = l.LeftOut
		}
	case incident.LogMessage:
		f["covers"] = l.Covers
		f["level"] = l.Message.Level
		f["text"] = l.Message.Text
		if l.Message.Error != "" {
			f["error"] = l.Message.Error
		}
		f["count"] = l.Message.Count
		f["first"] = fact.Time
		f["last"] = fact.End
	}
}

// fromRecord returns the two fields of a change's own record that the fact does
// not have. Both can be empty.
func fromRecord(raw json.RawMessage) (summary, commit string, err error) {
	if len(raw) == 0 {
		return "", "", nil
	}
	var r struct {
		Summary string `json:"short_description"`
		Commit  string `json:"u_git_commit"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return "", "", fmt.Errorf("reading the record of the change: %w", err)
	}
	return r.Summary, r.Commit, nil
}
