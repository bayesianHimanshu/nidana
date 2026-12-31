package check

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// E1 and E2 are changes, E3 is a number.
var items = []incident.Evidence{
	{ID: "E1", Fact: incident.Fact{Kind: incident.FactChange}},
	{ID: "E2", Fact: incident.Fact{Kind: incident.FactChange}},
	{ID: "E3", Fact: incident.Fact{Kind: incident.FactMetric}},
}

func claim(ids ...string) explain.Claim {
	return explain.Claim{Text: "Pages got slower.", Evidence: ids}
}

func suspect(id string) *string { return &id }

func TestAnswer(t *testing.T) {
	complete := evidence.Run{Collectors: []string{"changes", "metrics"}}
	gap := complete
	gap.Gaps = []incident.Gap{{Collector: "metrics", Reason: "down"}}
	interrupted := complete
	interrupted.Interrupted = true

	const (
		cause   = explain.LikelyCause
		unclear = explain.NotClear
		fine    = explain.NothingWrong
	)
	tests := []struct {
		name    string
		run     evidence.Run
		outcome explain.Outcome
		suspect *string
		claims  []explain.Claim

		want        explain.Outcome
		wantClaims  int
		wantSuspect bool
		wantDropped []string // a piece of each reason
		wantProblem []string // a piece of each problem
	}{
		{"a cause that is a change", complete, cause, suspect("E1"), []explain.Claim{claim("E1", "E3"), claim("E3")},
			cause, 2, true, nil, nil},
		{"a cause that is not a change", complete, cause, nil, []explain.Claim{claim("E3")},
			cause, 1, false, nil, nil},
		{"a cause that is not a change, one claim dropped", complete, cause, nil, []explain.Claim{claim("E3"), claim("E9")},
			cause, 1, false, []string{`"E9", which is not in this run`}, nil},
		{"a cause that is not a change, no claim left", complete, cause, nil, []explain.Claim{claim("E9")},
			unclear, 0, false, []string{`"E9"`}, []string{"no claim is left"}},
		{"a cause despite a gap", gap, cause, nil, []explain.Claim{claim("E3")},
			cause, 1, false, nil, nil},

		{"nothing wrong", complete, fine, nil, []explain.Claim{claim("E3")},
			fine, 1, false, nil, nil},
		{"nothing wrong, but there is a gap", gap, fine, nil, []explain.Claim{claim("E3")},
			unclear, 1, false, nil, []string{`"metrics" could not answer`}},
		{"nothing wrong, but interrupted", interrupted, fine, nil, []explain.Claim{claim("E3")},
			unclear, 1, false, nil, []string{"interrupted"}},
		{"nothing wrong, but a suspect", complete, fine, suspect("E1"), []explain.Claim{claim("E1")},
			unclear, 1, false, nil, []string{"nothing is wrong, but also suspects E1"}},
		{"nothing wrong, and nothing to show for it", complete, fine, nil, nil,
			unclear, 0, false, nil, []string{"no claim is left"}},

		{"not clear", complete, unclear, nil, nil,
			unclear, 0, false, nil, nil},
		{"not clear, with a suspect", gap, unclear, suspect("E2"), []explain.Claim{claim("E2")},
			unclear, 1, true, nil, nil},
		{"not clear, with an invented suspect", complete, unclear, suspect("E9"), []explain.Claim{claim("E2")},
			unclear, 1, false, nil, []string{`"E9" is not in this run`}},

		{"a claim without evidence", complete, cause, suspect("E1"), []explain.Claim{claim("E1"), claim()},
			cause, 1, true, []string{"cites no evidence"}, nil},
		{"a claim without text", complete, cause, suspect("E1"), []explain.Claim{claim("E1"), {Text: " ", Evidence: []string{"E1"}}},
			cause, 1, true, []string{"says nothing"}, nil},
		{"one of its IDs is invented", complete, cause, suspect("E1"), []explain.Claim{claim("E1"), claim("E1", "E4")},
			cause, 1, true, []string{`"E4"`}, nil},
		{"IDs that are only almost right", complete, cause, nil, []explain.Claim{claim("E3"), claim("e3"), claim("E3 "), claim("E1, E3"), claim("")},
			cause, 1, false, []string{`"e3"`, `"E3 "`, `"E1, E3"`, `""`}, nil},

		{"the suspect is a number", complete, cause, suspect("E3"), []explain.Claim{claim("E3")},
			unclear, 1, false, nil, []string{`E3 is not a change, but evidence of kind "metric"`}},
		{"the suspect is invented", complete, cause, suspect("CHG7"), []explain.Claim{claim("E1")},
			unclear, 1, false, nil, []string{`"CHG7" is not in this run`}},
		{"the suspect is empty", complete, cause, suspect(""), []explain.Claim{claim("E1")},
			unclear, 1, false, nil, []string{`"" is not in this run`}},
		{"no claim is about the suspect", complete, cause, suspect("E1"), []explain.Claim{claim("E2"), claim("E1", "E9")},
			unclear, 1, false, []string{`"E9"`}, []string{"cites the suspected change E1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := explain.Answer{
				Outcome: tt.outcome, Summary: "The model's summary.", Claims: tt.claims, SuspectedChange: tt.suspect,
				Confidence: explain.High, NextCheck: "Look at the logs.",
			}
			before := a
			r := Answer(a, tt.run, items)

			if r.Answer.Outcome != tt.want || len(r.Answer.Claims) != tt.wantClaims || (r.Answer.SuspectedChange != nil) != tt.wantSuspect {
				t.Errorf("result = %+v, want outcome %s, %d claims, a suspect: %v", r, tt.want, tt.wantClaims, tt.wantSuspect)
			}
			if len(r.Dropped) != len(tt.wantDropped) || len(r.Problems) != len(tt.wantProblem) {
				t.Fatalf("dropped = %+v, problems = %q; want %q and %q", r.Dropped, r.Problems, tt.wantDropped, tt.wantProblem)
			}
			for i, want := range tt.wantDropped {
				if !strings.Contains(r.Dropped[i].Reason, want) {
					t.Errorf("reason = %q, want %q", r.Dropped[i].Reason, want)
				}
			}
			for i, want := range tt.wantProblem {
				if !strings.Contains(r.Problems[i], want) {
					t.Errorf("problem = %q, want %q", r.Problems[i], want)
				}
			}

			// The summary goes exactly when the outcome does.
			if r.Overruled != (tt.outcome != tt.want) || (r.Answer.Summary == "") != r.Overruled || (r.Answer.Confidence == "") != r.Overruled {
				t.Errorf("overruled = %v, summary = %q, confidence = %q", r.Overruled, r.Answer.Summary, r.Answer.Confidence)
			}
			if !reflect.DeepEqual(a, before) {
				t.Errorf("the model's answer was changed: %+v", a)
			}
		})
	}
}

func TestEveryGapIsNamed(t *testing.T) {
	run := evidence.Run{Interrupted: true, Gaps: []incident.Gap{{Collector: "changes"}, {Collector: "metrics"}}}
	r := Answer(explain.Answer{Outcome: explain.NothingWrong, Claims: []explain.Claim{claim("E3")}}, run, items)
	got := strings.Join(r.Problems, "\n")
	if !strings.Contains(got, "changes") || !strings.Contains(got, "metrics") || !strings.Contains(got, "interrupted") {
		t.Errorf("problems = %q, want both collectors and the interruption", got)
	}
}
