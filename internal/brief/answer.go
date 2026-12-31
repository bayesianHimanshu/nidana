package brief

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/bayesianHimanshu/nidana/internal/check"
	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/llm"
)

// outcomes has the outcomes in words.
var outcomes = map[explain.Outcome]string{
	explain.LikelyCause:  "likely cause found",
	explain.NotClear:     "not clear",
	explain.NothingWrong: "nothing looks wrong",
}

// WriteAnswer prints a checked answer about run to w. What the model said and
// what code found out are always told apart.
func WriteAnswer(w io.Writer, run evidence.Run, items []incident.Evidence, r check.Result) error {
	var b strings.Builder
	a := r.Answer

	fmt.Fprintf(&b, "Service: %s\n", clean(run.Service))
	fmt.Fprintf(&b, "Window:  %s to %s UTC (%s)\n", clock(run.Since), clock(run.Until), length(run.Until.Sub(run.Since)))
	fmt.Fprintf(&b, "Asked:   %s\n", askedCollectors(run))

	fmt.Fprintf(&b, "\nOutcome: %s", outcomes[a.Outcome])
	if a.Confidence != "" {
		fmt.Fprintf(&b, " (the model's confidence: %s)", a.Confidence)
	}
	b.WriteString("\n")
	if a.Outcome == explain.NothingWrong {
		b.WriteString("  This covers only the collectors that were asked, see above.\n")
	}
	if r.Overruled {
		b.WriteString("  The model gave another outcome, but the check did not let it stand.\n")
	}
	for _, problem := range r.Problems {
		fmt.Fprintf(&b, "  Problem: %s\n", clean(problem))
	}
	if a.SuspectedChange != nil {
		fmt.Fprintf(&b, "Suspected change: %s\n", describeChange(*a.SuspectedChange, items))
	}

	if a.Summary != "" {
		b.WriteString("\nSummary, in the model's own words, not checked\n")
		if len(r.Dropped) > 0 {
			b.WriteString("  Careful: it may repeat a claim that was dropped, see below.\n")
		}
		fmt.Fprintf(&b, "  %s\n", clean(a.Summary))
	}

	b.WriteString("\nClaims\n")
	if len(a.Claims) == 0 {
		b.WriteString("  none\n")
	}
	for _, c := range a.Claims {
		fmt.Fprintf(&b, "  [%s] %s\n", clean(strings.Join(c.Evidence, ", ")), clean(c.Text))
	}
	if len(r.Dropped) > 0 {
		fmt.Fprintf(&b, "\nDropped claims: %d\n", len(r.Dropped))
		for _, d := range r.Dropped {
			fmt.Fprintf(&b, "  one, because %s\n", clean(d.Reason))
		}
	}

	if run.Interrupted {
		b.WriteString("\nINTERRUPTED: this run was stopped early, so it is incomplete.\n")
	}
	writeGaps(&b, run.Gaps)
	if len(a.CouldNotCheck) > 0 {
		b.WriteString("\nWhat the model could not check\n")
		for _, s := range a.CouldNotCheck {
			fmt.Fprintf(&b, "  %s\n", clean(s))
		}
	}
	if a.NextCheck != "" {
		fmt.Fprintf(&b, "\nNext check for a person, suggested by the model\n  %s\n", clean(a.NextCheck))
	}

	b.WriteString("\nWhat was checked: code made sure that the evidence behind each claim exists in\n" +
		"this run. It did not check that the evidence supports the claim, or that the\n" +
		"reasoning is right. Look at the evidence before you act.\n")

	_, err := io.WriteString(w, b.String())
	return err
}

// WriteCall prints what a call to the model used. savedTo is the file it was
// saved in, or empty if it could not be saved.
func WriteCall(w io.Writer, resp *llm.Response, savedTo string) error {
	model, cost := "not reported", "not reported"
	if resp.Model != "" {
		model = clean(resp.Model)
	}
	if resp.Cost != nil {
		// As many digits as it needs: a call can cost less than a cent.
		cost = "$" + strconv.FormatFloat(*resp.Cost, 'f', -1, 64)
	}
	tokens := "not reported"
	if resp.InputTokens > 0 || resp.OutputTokens > 0 {
		tokens = fmt.Sprintf("%d in, %d out", resp.InputTokens, resp.OutputTokens)
	}
	if savedTo == "" {
		savedTo = "no, this answer could not be saved"
	}
	_, err := fmt.Fprintf(w, "\nModel:  %s\nTokens: %s\nCost:   %s\nSaved:  %s\n", model, tokens, cost, savedTo)
	return err
}

// askedCollectors lists the collectors that were asked, and marks the ones that
// could not answer.
func askedCollectors(run evidence.Run) string {
	if len(run.Collectors) == 0 {
		return "not recorded"
	}
	var names []string
	for _, name := range run.Collectors {
		text := clean(name)
		if slices.ContainsFunc(run.Gaps, func(g incident.Gap) bool { return g.Collector == name }) {
			text += " (COULD NOT ANSWER)"
		}
		names = append(names, text)
	}
	return strings.Join(names, ", ")
}

// describeChange names a change by its ID, number, type and time.
func describeChange(id string, items []incident.Evidence) string {
	for _, e := range items {
		if e.ID == id {
			return fmt.Sprintf("[%s] %s, %s, started %s UTC", e.ID, clean(e.Fact.Subject), clean(e.Fact.Value), clock(e.Fact.Time))
		}
	}
	return clean(id)
}
