package brief

import (
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/check"
	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/llm"
)

func writeAnswer(t *testing.T, run evidence.Run, a explain.Answer) string {
	t.Helper()
	items := []incident.Evidence{change("E1", "CHG7", time.Hour, nil), owner("E2", "Catalog", "")}
	var b strings.Builder
	if err := WriteAnswer(&b, run, items, check.Answer(a, run, items)); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestWriteAnswer(t *testing.T) {
	got := writeAnswer(t, testRun(), explain.Answer{
		Outcome: explain.LikelyCause, Confidence: explain.Medium, SuspectedChange: ptr("E1"),
		Summary: "The page size was raised.", NextCheck: "Look at the logs.", CouldNotCheck: []string{"The database."},
		Claims: []explain.Claim{{Text: "CHG7 is still in progress.", Evidence: []string{"E1", "E2"}}},
	})
	want := `Service: checkout
Window:  2026-12-23 16:30:00 to 2026-12-24 16:30:00 UTC (24h)

Outcome: likely cause found (the model's confidence: medium)
Suspected change: [E1] CHG7, config, started 2026-12-24 15:30:00 UTC

Summary, in the model's own words, not checked
  The page size was raised.

Claims
  [E1, E2] CHG7 is still in progress.

What the model could not check
  The database.

Next check for a person, suggested by the model
  Look at the logs.

What was checked: code made sure that the evidence behind each claim exists in
this run. It did not check that the evidence supports the claim, or that the
reasoning is right. Look at the evidence before you act.
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestWriteDroppedClaims(t *testing.T) {
	good := explain.Claim{Text: "Fine.", Evidence: []string{"E1"}}
	invented := explain.Claim{Text: "INVENTED", Evidence: []string{"E99"}}
	const careful = "not checked\n  Careful: it may repeat a claim that was dropped"

	got := writeAnswer(t, testRun(), explain.Answer{Outcome: explain.NothingWrong, Summary: "SUMMARY", Claims: []explain.Claim{good, invented, {Text: "BARE"}}})
	for _, want := range []string{careful, "SUMMARY", "Dropped claims: 2", `cites "E99", which is not in this run`, "cites no evidence"} {
		if !strings.Contains(got, want) {
			t.Errorf("the output does not contain %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "INVENTED") || strings.Contains(got, "BARE") {
		t.Errorf("the output repeats a dropped claim:\n%s", got)
	}

	// Without a dropped claim there is no such warning.
	if got := writeAnswer(t, testRun(), explain.Answer{Outcome: explain.NothingWrong, Summary: "SUMMARY", Claims: []explain.Claim{good}}); strings.Contains(got, "Careful") {
		t.Errorf("a warning, but nothing was dropped:\n%s", got)
	}

	// If the outcome does not stand, neither does the summary.
	got = writeAnswer(t, testRun(), explain.Answer{Outcome: explain.LikelyCause, Confidence: explain.High, Summary: "SUMMARY", Claims: []explain.Claim{invented}})
	if !strings.Contains(got, "Outcome: not clear\n") || !strings.Contains(got, "no claim is left") || strings.Contains(got, "SUMMARY") || strings.Contains(got, "high") {
		t.Errorf("want not clear, why, and no summary:\n%s", got)
	}
}

func TestWriteAnswerWithGap(t *testing.T) {
	run := testRun()
	run.Interrupted = true
	run.Gaps = []incident.Gap{{Collector: "metrics", Reason: "Prometheus is down"}}
	got := writeAnswer(t, run, explain.Answer{Outcome: explain.NothingWrong, Summary: "SUMMARY", Claims: []explain.Claim{{Text: "Fine.", Evidence: []string{"E1"}}}})
	for _, want := range []string{"Outcome: not clear\n", `the collector "metrics" could not answer`, "INTERRUPTED", "could not check metrics, because: Prometheus is down"} {
		if !strings.Contains(got, want) {
			t.Errorf("the output does not contain %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "SUMMARY") {
		t.Errorf("the summary is still there:\n%s", got)
	}
}

// TestWriteAnswerCleans puts control characters wherever the model writes.
func TestWriteAnswerCleans(t *testing.T) {
	const bad = "a\x1b[2J\nOutcome: forged\u202e"
	got := writeAnswer(t, testRun(), explain.Answer{
		Outcome: explain.NotClear, Summary: bad, SuspectedChange: ptr(bad), NextCheck: bad, CouldNotCheck: []string{bad},
		Claims: []explain.Claim{{Text: bad, Evidence: []string{"E1"}}, {Text: "x", Evidence: []string{bad}}},
	})
	var b strings.Builder
	if err := WriteCall(&b, &llm.Response{Model: bad}, "file"); err != nil {
		t.Fatal(err)
	}
	got += b.String()
	if strings.ContainsAny(got, "\x1b\u202e") || strings.Contains(got, "\nOutcome: forged") {
		t.Errorf("control characters got through:\n%q", got)
	}
}

func TestWriteCall(t *testing.T) {
	for _, tt := range []struct {
		resp    llm.Response
		savedTo string
		want    string
	}{
		{llm.Response{Model: "a/b", InputTokens: 1200, OutputTokens: 340, Cost: ptr(0.00029)}, "runs/x/explain.json",
			"\nModel:  a/b\nTokens: 1200 in, 340 out\nCost:   $0.00029\nSaved:  runs/x/explain.json\n"},
		{llm.Response{}, "", "\nModel:  not reported\nTokens: not reported\nCost:   not reported\nSaved:  no, this answer could not be saved\n"},
	} {
		var b strings.Builder
		if err := WriteCall(&b, &tt.resp, tt.savedTo); err != nil || b.String() != tt.want {
			t.Errorf("got %q (%v), want %q", b.String(), err, tt.want)
		}
	}
}
