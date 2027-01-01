package score

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bayesianHimanshu/nidana/internal/ask"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/llm"
)

// try is a made-up try. It took this many seconds.
func try(job, number int, o explain.Outcome, suspect string, confidence explain.Confidence, seconds float64) Try {
	c := answered(o, suspect)
	c.Checked.Answer.Confidence = confidence
	c.Checked.Answer.Summary = "Summary " + string(rune('A'+10*job+number))
	c.Response = &llm.Response{}
	c.Prompt = explain.Prompt{System: "rules"}
	return Try{Job: job, Number: number, Seconds: seconds, Call: c}
}

func testReport(t *testing.T) Report {
	jobs := append(twoJobs(t), twoJobs(t)[0])
	jobs[0].Folder, jobs[1].Folder, jobs[2].Folder = "runs/a", "runs/b", "runs/c"
	tries := []Try{
		try(0, 1, explain.LikelyCause, "E1", explain.High, 1),
		try(0, 2, explain.LikelyCause, "", explain.Low, 2),
		try(0, 3, explain.NothingWrong, "", explain.High, 3),
		{Job: 0, Number: 4, Seconds: 99, Call: ask.Call{Error: "bad\x1b[2J\nforged"}},
		try(1, 1, explain.NothingWrong, "", explain.High, 4),
		try(1, 2, explain.LikelyCause, "E1", explain.Medium, 5),
		try(2, 1, explain.NotClear, "", explain.Low, 6),
	}
	for i := range tries {
		tries[i].Verdict = Judge(jobs[tries[i].Job].Label, tries[i].Call)
	}
	tries[5].Call.Checked.Answer.Summary = "bad\x1b[2J\nforged"
	return Report{
		Started: planted, Model: "a/b", Commit: "abc", Uncommitted: true, SystemPrompt: HashPrompt(jobs), TriesPerRun: 4,
		Spent: Spent{Known: 0.03, Guessed: 0.01, Unpriced: 1}, Runs: NewResults(jobs, tries),
		Refused: []Refused{{"runs/d", "too soon"}},
	}
}

func TestReport(t *testing.T) {
	r := testReport(t)
	var b strings.Builder
	if err := r.Write(&b); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	for _, want := range []string{
		"Score of a/b, 4 tries for each run\n",
		"FAULTY runs: 2\n  runs/a\n    faulty: catalog, the true change is [E1] CHG7 (inc-1)\n" +
			"    right: 1 of 3 answers (95% range: 6% to 79%)\n    wrong: 2, unsure: 0, calls that failed: 1\n" +
			"    the check overruled 0 and dropped claims in 0\n" +
			"    suspected changes, in 3 answers:\n      [E1] CHG7 config, started 12:00:00: 1  <- the true one\n      none: 2\n",
		"  Total of 2 runs\n    right: 1 of 4 answers\n    wrong: 2, unsure: 1, calls that failed: 1\n", // and no range
		"No range for the total: tries on the same run are alike",
		"HEALTHY runs: 1\n  runs/b\n    healthy: catalog, nothing was planted\n    right: 1 of 2 answers (95% range: 9% to 91%)\n    false alarm: 1,",
		`"Healthy" only means that we planted nothing.`,
		"Refused runs: 1. They are not scored.\n  runs/d\n    too soon\n",
		"Wrong answers and false alarms: 3, of which 1 with high confidence\n" +
			"  high confidence, wrong: runs/a, try 3\n    nothing_wrong\n    \"Summary D\"\n" +
			"  medium confidence, false alarm: runs/b, try 2\n    likely_cause, suspects E1\n    \"bad\\x1b[2J\\nforged\"\n" +
			"  low confidence, wrong: runs/a, try 2\n    likely_cause\n    \"Summary C\"\n",
		"Calls that failed: 1. They are in no count of answers.\n  runs/a, try 4: \"bad\\x1b[2J\\nforged\"\n",
		"Total: at least $0.0300 for 7 calls\n  1 calls came back without a cost. The limit counted them as $0.0100.\n",
		"For each right answer: at least $0.0150 (1 faulty, 1 healthy)\n",
		"Median time of a call that got a response: 3.5s\n",
		"Commit abc, with UNCOMMITTED CHANGES\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the report does not contain\n%s\nit is:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "95% range"); n != 3 {
		t.Errorf("%d ranges, want one for each run and none for the total", n)
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("a control character got through: %q", got)
	}
}

func TestReportWithLittle(t *testing.T) {
	jobs := twoJobs(t)[:1]
	r := Report{Stopped: "it was interrupted", Runs: NewResults(jobs, nil)}
	var b strings.Builder
	if err := r.Write(&b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"STOPPED EARLY: it was interrupted", "right: 0 of 0 answers\n", "HEALTHY runs: 0\n  Nothing is known", "For each right answer: there is none"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the report does not contain %q:\n%s", want, &b)
		}
	}
	if strings.Contains(b.String(), "range") || strings.Contains(b.String(), "Total of") {
		t.Errorf("a range or a total without a reason:\n%s", &b)
	}
}

func TestSave(t *testing.T) {
	dir := t.TempDir()
	r := testReport(t)
	for _, want := range []string{"score-20261224T120000Z.json", "score-20261224T120000Z-2.json"} {
		path, err := r.Save(dir)
		if err != nil || path != filepath.Join(dir, want) {
			t.Fatalf("path = %s (%v), want %s", path, err, want)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: rights = %v (%v), want only the owner", path, info.Mode(), err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "score-20261224T120000Z.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved Report
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Runs) != 3 || len(saved.Runs[0].Tries) != 4 || saved.Runs[0].Tries[2].Call.Checked.Answer.Summary != "Summary D" ||
		saved.Model != "a/b" || saved.Commit != "abc" || !saved.Uncommitted || len(saved.SystemPrompt) != 64 || saved.Runs[0].Label.Incident.ChangeID != "CHG7" {
		t.Errorf("saved = %+v, want everything", saved)
	}
	// Once for each run is enough.
	if saved.Runs[0].Prompt.System == "" || strings.Contains(string(raw), `"system": "rules"`) {
		t.Error("the prompt is not saved once for each run")
	}
}

func TestCheckFolder(t *testing.T) {
	top := t.TempDir()
	for _, dir := range []string{"repo/.git", "repo/sub", "truth", "x/runs", "run"} {
		if err := os.MkdirAll(filepath.Join(top, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(top, "run", "run.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(top, "repo"), filepath.Join(top, "link")); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{
		"scores": "", "new/scores": "", "running": "",
		"repo": "Git repository", "repo/sub": "Git repository", "repo/new/scores": "Git repository", "link/new": "Git repository",
		"x/runs": "where runs are", "x/runs/new": "where runs are", "run/scores": "where runs are",
		"truth": "true cause",
	} {
		err := CheckFolder(filepath.Join(top, dir), filepath.Join(top, "truth"))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: err = %v, want %q", dir, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(top, "new")); err == nil {
		t.Error("the check made a folder")
	}
}

func TestMedian(t *testing.T) {
	if got := median([]float64{9, 1, 5}); got != 5 {
		t.Errorf("median of three = %v, want 5", got)
	}
	if got := median([]float64{9, 1, 5, 2}); got != 3.5 {
		t.Errorf("median of four = %v, want 3.5", got)
	}
}
