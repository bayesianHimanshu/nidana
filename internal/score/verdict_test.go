package score

import (
	"math"
	"testing"

	"github.com/bayesianHimanshu/nidana/internal/ask"
	"github.com/bayesianHimanshu/nidana/internal/check"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

func answered(o explain.Outcome, suspect string) ask.Call {
	a := explain.Answer{Outcome: o}
	if suspect != "" {
		a.SuspectedChange = &suspect
	}
	return ask.Call{Checked: &check.Result{Answer: a}}
}

func TestJudge(t *testing.T) {
	faulty, healthy := Label{Kind: Faulty, TrueChange: "E2"}, Label{Kind: Healthy}
	// The cause is in another service. The true change is not in the evidence, or is.
	elsewhere, seen := Label{Kind: Faulty, Elsewhere: true}, Label{Kind: Faulty, Elsewhere: true, TrueChange: "E2"}
	emptyID := answered(explain.LikelyCause, "")
	emptyID.Checked.Answer.SuspectedChange = new(string)
	tests := []struct {
		name  string
		label Label
		call  ask.Call
		want  Verdict
	}{
		{"faulty, the true change", faulty, answered(explain.LikelyCause, "E2"), Right},
		{"faulty, another change", faulty, answered(explain.LikelyCause, "E1"), Wrong},
		{"faulty, a harmless change", Label{Kind: Faulty, TrueChange: "E2", Incident: &truth.Record{Harmless: []string{"CHG3"}}}, answered(explain.LikelyCause, "E3"), Wrong},
		{"faulty, a cause without a change", faulty, answered(explain.LikelyCause, ""), Wrong},
		{"faulty, nothing wrong", faulty, answered(explain.NothingWrong, ""), Wrong},
		{"faulty, not clear", faulty, answered(explain.NotClear, ""), Unsure},
		{"faulty, not clear, but the true change is suspected", faulty, answered(explain.NotClear, "E2"), Unsure},
		{"faulty, failed", faulty, ask.Call{Error: "x"}, Failed},
		{"elsewhere, a cause without a change", elsewhere, answered(explain.LikelyCause, ""), NoChangeNamed},
		{"elsewhere, a change", elsewhere, answered(explain.LikelyCause, "E1"), Wrong},
		{"elsewhere, a change with an empty ID", elsewhere, emptyID, Wrong},
		{"elsewhere, nothing wrong", elsewhere, answered(explain.NothingWrong, ""), Wrong},
		{"elsewhere, not clear", elsewhere, answered(explain.NotClear, ""), Unsure},
		{"elsewhere, failed", elsewhere, ask.Call{Error: "x"}, Failed},
		{"elsewhere but seen, the true change", seen, answered(explain.LikelyCause, "E2"), Right},
		{"elsewhere but seen, another change", seen, answered(explain.LikelyCause, "E1"), Wrong},
		{"elsewhere but seen, a cause without a change", seen, answered(explain.LikelyCause, ""), NoChangeNamed},
		{"healthy, nothing wrong", healthy, answered(explain.NothingWrong, ""), Right},
		{"healthy, a change", healthy, answered(explain.LikelyCause, "E2"), FalseAlarm},
		{"healthy, a cause without a change", healthy, answered(explain.LikelyCause, ""), FalseAlarm},
		{"healthy, not clear", healthy, answered(explain.NotClear, ""), Unsure},
		{"healthy, failed", healthy, ask.Call{Error: "x"}, Failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Judge(tt.label, tt.call); got != tt.want {
				t.Errorf("verdict = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestCount(t *testing.T) {
	overruled := answered(explain.NotClear, "")
	overruled.Checked.Overruled = true
	overruled.Checked.Dropped = make([]check.Dropped, 3) // counts once: it is one answer
	got := count([]Try{
		{Verdict: Right, Call: answered(explain.LikelyCause, "E2")}, {Verdict: Wrong}, {Verdict: FalseAlarm},
		{Verdict: Unsure, Call: overruled}, {Verdict: Failed}, {Verdict: Failed}, {Verdict: NoChangeNamed},
	})
	if want := (Counts{Right: 1, Wrong: 1, FalseAlarm: 1, Unsure: 1, Failed: 2, NoChangeNamed: 1, Overruled: 1, Dropped: 1}); got != want {
		t.Errorf("counts = %+v, want %+v", got, want)
	}
	if got.Answers() != 5 {
		t.Errorf("answers = %d, want 5 without the failed calls", got.Answers())
	}
}

// TestWilson uses values that can be worked out by hand or looked up. For 0 of n
// the upper end is z²/(n+z²).
func TestWilson(t *testing.T) {
	for _, tt := range []struct {
		k, n     int
		from, to float64
	}{
		{0, 10, 0, 0.2775},
		{10, 10, 0.7225, 1},
		{9, 10, 0.5958, 0.9821},
		{5, 10, 0.2366, 0.7634},
		{0, 1, 0, 0.7935},
		{1, 1, 0.2065, 1},
		{50, 100, 0.4038, 0.5962},
		{81, 263, 0.2553, 0.3662}, // from Newcombe's paper of 1998
	} {
		got := wilson(tt.k, tt.n)
		if math.Abs(got.From-tt.from) > 0.0001 || math.Abs(got.To-tt.to) > 0.0001 {
			t.Errorf("%d of %d = %.4f to %.4f, want %.4f to %.4f", tt.k, tt.n, got.From, got.To, tt.from, tt.to)
		}
	}
}
