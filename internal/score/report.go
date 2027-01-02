package score

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/explain"
)

// Report is everything about one scoring. It is saved as it is.
type Report struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Model    string    `json:"model"` // the one we asked for; each call says which one answered

	// These three say what was measured, to compare it with a later score.
	Commit       string `json:"commit"`
	Uncommitted  bool   `json:"uncommitted"`   // there were changes that are not in the commit
	SystemPrompt string `json:"system_prompt"` // the SHA-256 of our rules

	TriesPerRun int         `json:"tries_per_run"`
	MaxCost     float64     `json:"max_cost"`
	Stopped     string      `json:"stopped"` // why it ended early; empty if it did not
	Spent       Spent       `json:"spent"`
	Runs        []RunResult `json:"runs"`
	Refused     []Refused   `json:"refused"`
}

// RunResult is the score of one run.
type RunResult struct {
	Folder  string         `json:"folder"`
	Service string         `json:"service"`
	Since   time.Time      `json:"since"`
	Until   time.Time      `json:"until"`
	Label   Label          `json:"label"`
	Counts  Counts         `json:"counts"`
	Changes []Suspect      `json:"changes"` // null for a healthy run
	Range   *Range         `json:"range"`   // of the share of right answers; null without an answer, or if none can be right
	Prompt  explain.Prompt `json:"prompt"`  // the same for every try
	Tries   []Try          `json:"tries"`
}

// NewResults adds up the tries for each job.
func NewResults(jobs []Job, tries []Try) []RunResult {
	var results []RunResult
	for i, job := range jobs {
		r := RunResult{
			Folder: job.Folder, Service: job.Run.Service, Since: job.Run.Since, Until: job.Run.Until,
			Label: job.Label, Prompt: job.Question.Prompt, Tries: []Try{},
		}
		for _, t := range tries {
			if t.Job == i {
				t.Call.Prompt = explain.Prompt{} // r has it
				r.Tries = append(r.Tries, t)
			}
		}
		r.Counts = count(r.Tries)
		r.Changes = countSuspects(job.Changes, r.Tries)
		if n := r.Counts.Answers(); n > 0 && job.Label.canBeRight() {
			w := wilson(r.Counts.Right, n)
			r.Range = &w
		}
		results = append(results, r)
	}
	return results
}

// HashPrompt returns the SHA-256 of our rules, which are the same for every run.
func HashPrompt(jobs []Job) string {
	if len(jobs) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(jobs[0].Question.Prompt.System))
	return hex.EncodeToString(sum[:])
}

// WriteLabels prints what the right answer about each run is.
func WriteLabels(w io.Writer, jobs []Job, refused []Refused) error {
	var b strings.Builder
	for _, job := range jobs {
		fmt.Fprintf(&b, "%s\n  %s\n", job.Folder, describeLabel(job.Run.Service, job.Label))
		writeUnseen(&b, job.Run.Service, job.Label, job.Changes)
	}
	writeHealthyNote(&b, slices.ContainsFunc(jobs, func(j Job) bool { return j.Label.Kind == Healthy }))
	writeRefused(&b, refused)
	_, err := io.WriteString(w, b.String())
	return err
}

// Write prints the report. %q is used for all text that comes from a model, from
// OpenRouter or from the evidence, so that it cannot add lines of its own or
// change what the terminal shows.
func (r Report) Write(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Score of %s, %d tries for each run\n", r.Model, r.TriesPerRun)
	if r.Stopped != "" {
		fmt.Fprintf(&b, "STOPPED EARLY: %s. There are fewer tries than you asked for.\n", r.Stopped)
	}

	here, elsewhere := r.runs(Faulty, false), r.runs(Faulty, true)
	if len(here) > 0 || len(elsewhere) == 0 {
		writeRuns(&b, "FAULTY runs", Faulty, here)
	}
	if len(elsewhere) > 0 {
		writeRuns(&b, "FAULTY runs with the cause in another service", Faulty, elsewhere)
	}
	writeRuns(&b, "HEALTHY runs", Healthy, r.runs(Healthy, false))
	writeRefused(&b, r.Refused)
	r.writeMistakes(&b)
	r.writeNoChangeNamed(&b)
	r.writeFailed(&b)
	r.writeCost(&b)

	fmt.Fprintf(&b, "\nMeasured\n  Commit %s", r.Commit)
	if r.Uncommitted {
		b.WriteString(", with UNCOMMITTED CHANGES")
	}
	fmt.Fprintf(&b, "\n  System prompt %.12s\n", r.SystemPrompt)
	_, err := io.WriteString(w, b.String())
	return err
}

// runs returns the runs of one kind, with the cause in another service or not.
func (r Report) runs(kind Kind, elsewhere bool) []RunResult {
	var runs []RunResult
	for _, x := range r.Runs {
		if x.Label.Kind == kind && x.Label.Elsewhere == elsewhere {
			runs = append(runs, x)
		}
	}
	return runs
}

// writeRuns prints runs that are alike, and their total. Different ones are never added
// up: a model that always sees a problem would look half right.
func writeRuns(b *strings.Builder, title string, kind Kind, runs []RunResult) {
	fmt.Fprintf(b, "\n%s: %d\n", title, len(runs))
	if len(runs) == 0 {
		fmt.Fprintf(b, "  Nothing is known about how it does on %s runs.\n", kind)
		return
	}
	var all []Try
	for _, x := range runs {
		fmt.Fprintf(b, "  %s\n    %s\n", x.Folder, describeLabel(x.Service, x.Label))
		writeCounts(b, x.Label, x.Counts, x.Range)
		if kind == Faulty {
			writeSuspects(b, x.Changes, x.Counts.Answers())
			writeUnseen(b, x.Service, x.Label, x.Changes)
		}
		all = append(all, x.Tries...)
	}
	if len(runs) > 1 {
		fmt.Fprintf(b, "  Total of %d runs\n", len(runs))
		label := runs[0].Label
		for _, x := range runs {
			if x.Label.canBeRight() {
				label = x.Label // then the total has a share of right answers too
			}
		}
		writeCounts(b, label, count(all), nil)
		b.WriteString("    No range for the total: tries on the same run are alike, so it would look\n" +
			"    more certain than it is.\n")
	}
	writeHealthyNote(b, kind == Healthy)
}

// writeCounts prints the counts of runs with a label like l. rng is nil if there is no
// range to show.
func writeCounts(b *strings.Builder, l Label, c Counts, rng *Range) {
	if l.canBeRight() {
		fmt.Fprintf(b, "    right: %d of %d answers", c.Right, c.Answers())
	} else {
		fmt.Fprintf(b, "    right: not possible, in %d answers", c.Answers())
	}
	if rng != nil {
		fmt.Fprintf(b, " (95%% range: %.0f%% to %.0f%%)", 100*rng.From, 100*rng.To)
	}
	bad, name := c.Wrong, Wrong
	if l.Kind == Healthy {
		bad, name = c.FalseAlarm, FalseAlarm
	}
	b.WriteString("\n    ")
	if l.Elsewhere {
		fmt.Fprintf(b, "%s: %d, ", NoChangeNamed, c.NoChangeNamed)
	}
	fmt.Fprintf(b, "%s: %d, unsure: %d, calls that failed: %d\n", name, bad, c.Unsure, c.Failed)
	fmt.Fprintf(b, "    the check overruled %d and dropped claims in %d\n", c.Overruled, c.Dropped)
}

// mistake is a wrong answer or a false alarm.
type mistake struct {
	folder string
	try    Try
}

// writeMistakes lists every wrong answer and false alarm, the most confident first:
// those would mislead a person the most.
func (r Report) writeMistakes(b *strings.Builder) {
	var mistakes []mistake
	high := 0
	for _, x := range r.Runs {
		for _, t := range x.Tries {
			if t.Verdict != Wrong && t.Verdict != FalseAlarm {
				continue
			}
			mistakes = append(mistakes, mistake{x.Folder, t})
			if t.Call.Checked.Answer.Confidence == explain.High {
				high++
			}
		}
	}
	fmt.Fprintf(b, "\nWrong answers and false alarms: %d, of which %d with high confidence\n", len(mistakes), high)

	order := []explain.Confidence{explain.High, explain.Medium, explain.Low}
	slices.SortStableFunc(mistakes, func(x, y mistake) int {
		return cmp.Compare(slices.Index(order, x.try.Call.Checked.Answer.Confidence), slices.Index(order, y.try.Call.Checked.Answer.Confidence))
	})
	for _, m := range mistakes {
		a := m.try.Call.Checked.Answer
		said := string(a.Outcome)
		if a.SuspectedChange != nil {
			said += ", suspects " + *a.SuspectedChange
		}
		fmt.Fprintf(b, "  %s confidence, %s: %s, try %d\n    %s\n    %q\n", a.Confidence, m.try.Verdict, m.folder, m.try.Number, said, a.Summary)
	}
}

// writeNoChangeNamed lists the summaries of the answers that only a person can judge.
func (r Report) writeNoChangeNamed(b *strings.Builder) {
	var lines []string
	for _, x := range r.Runs {
		for _, t := range x.Tries {
			if t.Verdict == NoChangeNamed {
				a := t.Call.Checked.Answer
				lines = append(lines, fmt.Sprintf("  %s confidence: %s, try %d, the cause is in %s\n    %q\n",
					a.Confidence, x.Folder, t.Number, x.Label.Incident.Service, a.Summary))
			}
		}
	}
	if len(lines) > 0 {
		fmt.Fprintf(b, "\nNo change named: %d. Judge these yourself: do they blame the right service?\n%s", len(lines), strings.Join(lines, ""))
	}
}

func (r Report) writeFailed(b *strings.Builder) {
	var lines []string
	for _, x := range r.Runs {
		for _, t := range x.Tries {
			if t.Verdict == Failed {
				lines = append(lines, fmt.Sprintf("  %s, try %d: %q\n", x.Folder, t.Number, t.Call.Error))
			}
		}
	}
	if len(lines) > 0 {
		fmt.Fprintf(b, "\nCalls that failed: %d. They are in no count of answers.\n%s", len(lines), strings.Join(lines, ""))
	}
}

func (r Report) writeCost(b *strings.Builder) {
	calls, hopeless, right := 0, 0, map[Kind]int{}
	var seconds []float64
	for _, x := range r.Runs {
		calls += len(x.Tries)
		if !x.Label.canBeRight() {
			hopeless += len(x.Tries)
		}
		right[x.Label.Kind] += x.Counts.Right
		for _, t := range x.Tries {
			if t.Call.Response != nil {
				seconds = append(seconds, t.Seconds)
			}
		}
	}

	atLeast := ""
	if r.Spent.Unpriced > 0 {
		atLeast = "at least "
	}
	fmt.Fprintf(b, "\nCost\n  Total: %s$%.4f for %d calls\n", atLeast, r.Spent.Known, calls)
	if r.Spent.Unpriced > 0 {
		fmt.Fprintf(b, "  %d calls came back without a cost. The limit counted them as $%.4f.\n", r.Spent.Unpriced, r.Spent.Guessed)
	}
	if n := right[Faulty] + right[Healthy]; n > 0 {
		fmt.Fprintf(b, "  For each right answer: %s$%.4f (%d faulty, %d healthy)\n", atLeast, r.Spent.Known/float64(n), right[Faulty], right[Healthy])
	} else {
		b.WriteString("  For each right answer: there is none\n")
	}
	if hopeless > 0 {
		fmt.Fprintf(b, "  This includes %d calls about runs for which no answer can be right.\n", hopeless)
	}
	if len(seconds) > 0 {
		fmt.Fprintf(b, "  Median time of a call that got a response: %.1fs\n", median(seconds))
	}
}

// median returns the middle value. If there are two, it is halfway between them.
func median(values []float64) float64 {
	s := slices.Sorted(slices.Values(values))
	middle := len(s) / 2
	if len(s)%2 == 1 {
		return s[middle]
	}
	return (s[middle-1] + s[middle]) / 2
}

func describeLabel(service string, l Label) string {
	if l.Kind == Healthy {
		return fmt.Sprintf("healthy: %s, nothing was planted", service)
	}
	if l.TrueChange == "" {
		return fmt.Sprintf("faulty: %s, but the cause is in %s; the true change %s is not in the evidence, so \"right\" is not possible (%s)",
			service, l.Incident.Service, l.Incident.ChangeID, l.Incident.IncidentID)
	}
	if l.Elsewhere {
		service += ", but the cause is in " + l.Incident.Service
	}
	return fmt.Sprintf("faulty: %s, the true change is [%s] %s (%s)", service, l.TrueChange, l.Incident.ChangeID, l.Incident.IncidentID)
}

func writeRefused(b *strings.Builder, refused []Refused) {
	if len(refused) == 0 {
		return
	}
	fmt.Fprintf(b, "\nRefused runs: %d. They are not scored.\n", len(refused))
	for _, x := range refused {
		fmt.Fprintf(b, "  %s\n    %s\n", x.Folder, x.Reason)
	}
}

func writeHealthyNote(b *strings.Builder, show bool) {
	if show {
		b.WriteString("  \"Healthy\" only means that we planted nothing. Something else can have been wrong.\n")
	}
}
