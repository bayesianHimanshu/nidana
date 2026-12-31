package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// Result is an answer after the check.
type Result struct {
	// Answer is what is left of the model's answer.
	Answer explain.Answer `json:"answer"`
	// Overruled is true if the model gave another outcome than "not clear", and
	// the check did not let it stand. Answer then has no summary and no
	// confidence, because both were about the other outcome.
	Overruled bool `json:"overruled"`
	// Problems says what was wrong with the outcome or the suspected change.
	Problems []string `json:"problems"`
	// Dropped has the claims that were taken out.
	Dropped []Dropped `json:"dropped"`
}

// Dropped is a claim that was taken out, and why.
type Dropped struct {
	Claim  explain.Claim `json:"claim"`
	Reason string        `json:"reason"`
}

// Answer checks a against the run that it is about. It does not change a.
func Answer(a explain.Answer, run evidence.Run, items []incident.Evidence) Result {
	kinds := map[string]incident.FactKind{} // by evidence ID
	for _, e := range items {
		kinds[e.ID] = e.Fact.Kind
	}

	r := Result{Answer: a, Problems: []string{}, Dropped: []Dropped{}}
	r.Answer.Claims = []explain.Claim{}
	for _, c := range a.Claims {
		if reason := whyDrop(c, kinds); reason != "" {
			r.Dropped = append(r.Dropped, Dropped{Claim: c, Reason: reason})
			continue
		}
		r.Answer.Claims = append(r.Answer.Claims, c)
	}

	// "Not clear" needs no claim. The other outcomes say something about the
	// service, so something must support them.
	if a.Outcome != explain.NotClear && len(r.Answer.Claims) == 0 {
		r.Problems = append(r.Problems, "no claim is left that cites evidence of this run")
	}
	if a.SuspectedChange != nil {
		if problem := whyNotSuspect(*a.SuspectedChange, a.Outcome, r.Answer.Claims, kinds); problem != "" {
			r.Problems = append(r.Problems, problem)
			r.Answer.SuspectedChange = nil
		}
	}
	if a.Outcome == explain.NothingWrong {
		r.Problems = append(r.Problems, whyIncomplete(run)...)
	}

	if a.Outcome != explain.NotClear && len(r.Problems) > 0 {
		r.Overruled = true
		r.Answer.Outcome = explain.NotClear
		r.Answer.Summary = ""
		r.Answer.Confidence = ""
	}
	return r
}

// whyDrop returns why a claim cannot stay, or "" if it can. One bad ID is
// enough: we cannot know how much of the claim rests on it.
func whyDrop(c explain.Claim, kinds map[string]incident.FactKind) string {
	if strings.TrimSpace(c.Text) == "" {
		return "it says nothing"
	}
	if len(c.Evidence) == 0 {
		return "it cites no evidence"
	}
	for _, id := range c.Evidence {
		if _, ok := kinds[id]; !ok {
			return fmt.Sprintf("it cites %q, which is not in this run", id)
		}
	}
	return ""
}

// whyNotSuspect returns why the change with this ID cannot be the suspected one,
// or "" if it can. claims are the ones that are left.
func whyNotSuspect(id string, outcome explain.Outcome, claims []explain.Claim, kinds map[string]incident.FactKind) string {
	kind, ok := kinds[id]
	switch {
	case !ok:
		return fmt.Sprintf("the suspected change %q is not in this run", id)
	case kind != incident.FactChange:
		return fmt.Sprintf("the suspected change %s is not a change, but evidence of kind %q", id, kind)
	case outcome == explain.NothingWrong:
		return fmt.Sprintf("the model said that nothing is wrong, but also suspects %s", id)
	case !slices.ContainsFunc(claims, func(c explain.Claim) bool { return slices.Contains(c.Evidence, id) }):
		return fmt.Sprintf("no claim that is left cites the suspected change %s", id)
	}
	return ""
}

// whyIncomplete returns what keeps us from saying that nothing is wrong.
func whyIncomplete(run evidence.Run) []string {
	var problems []string
	if run.Interrupted {
		problems = append(problems, "the run was interrupted, so something could have been missed")
	}
	for _, g := range run.Gaps {
		problems = append(problems, fmt.Sprintf("the collector %q could not answer, so something could have been missed", g.Collector))
	}
	return problems
}
