package score

import (
	"context"
	"path/filepath"
	"slices"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/ask"
	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/llm"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

const (
	maxCalls    = 4    // at the same time
	maxUnpriced = 3    // calls without a cost, before no new one starts
	firstGuess  = 0.01 // dollars, for a call without a cost while no cost is known
)

// Job is a run that can be scored.
type Job struct {
	Folder   string
	Run      evidence.Run
	Label    Label
	Changes  []Suspect // the changes in the evidence of a faulty run, not counted yet
	Question *ask.Question
}

// Refused is a run that cannot be scored, and why.
type Refused struct {
	Folder string `json:"folder"`
	Reason string `json:"reason"`
}

// Prepare reads and labels the runs in folders.
func Prepare(folders []string, records []truth.Record) ([]Job, []Refused) {
	jobs, refused := []Job{}, []Refused{}
	seen := map[string]bool{}
	for _, folder := range folders {
		job, err := prepare(folder, records)
		name := filepath.Clean(folder)
		switch {
		case seen[name]:
			refused = append(refused, Refused{folder, "it is given twice"})
		case err != nil:
			refused = append(refused, Refused{folder, err.Error()})
		default:
			jobs = append(jobs, job)
		}
		seen[name] = true
	}
	return jobs, refused
}

func prepare(folder string, records []truth.Record) (Job, error) {
	run, items, err := evidence.Load(folder)
	if err != nil {
		return Job{}, err
	}
	// The question is written from the run alone, before we look at the truth.
	question, err := ask.NewQuestion(run, items)
	if err != nil {
		return Job{}, err
	}
	label, err := LabelRun(run, items, records)
	if err != nil {
		return Job{}, err
	}
	return Job{Folder: folder, Run: run, Label: label, Changes: suspects(label, items), Question: question}, nil
}

// Options says how to ask.
type Options struct {
	Client  *llm.Client
	Model   string
	Tries   int     // for each run
	MaxCost float64 // in dollars
	Now     func() time.Time
	Done    func(Try) // called after each call; never by two goroutines at once
}

// Spent is what the calls cost, as far as we know.
type Spent struct {
	Known    float64 `json:"known"`    // in dollars
	Guessed  float64 `json:"guessed"`  // for the calls without a cost
	Unpriced int     `json:"unpriced"` // how many calls have no cost
}

// add counts one call.
func (s *Spent) add(c ask.Call, dearest *float64) {
	if c.Response != nil && c.Response.Cost != nil && *c.Response.Cost >= 0 {
		s.Known += *c.Response.Cost
		*dearest = max(*dearest, *c.Response.Cost)
		return
	}
	// Such a call can have cost money all the same. Guess high.
	guess := *dearest
	if guess == 0 {
		guess = firstGuess
	}
	s.Unpriced++
	s.Guessed += guess
}

// AskAll asks about every job as often as opts says. It returns the tries, in the
// order of the jobs, and why it stopped early, if it did.
//
// When stop is done, no new call starts, and those under way can finish. When ctx
// is done, they are cancelled.
func AskAll(stop, ctx context.Context, jobs []Job, opts Options) (tries []Try, spent Spent, stopped string) {
	results := make(chan Try)
	total := len(jobs) * opts.Tries
	started, running := 0, 0
	dearest := 0.0 // the highest cost of a call so far

	// Only this goroutine counts and decides, so nothing needs a lock. The calls
	// themselves run in their own goroutines and send back what they got.
	for {
		for started < total && running < maxCalls && stopped == "" {
			switch {
			case stop.Err() != nil || ctx.Err() != nil:
				stopped = "it was interrupted"
			case spent.Known+spent.Guessed >= opts.MaxCost:
				stopped = "the cost limit was reached"
			case spent.Unpriced >= maxUnpriced:
				stopped = "too many calls came back without a cost"
			default:
				// First try 1 of every run, then try 2, and so on. So if it stops
				// early, no run has many more tries than another.
				job, number := started%len(jobs), started/len(jobs)+1
				go func() { results <- askOnce(ctx, jobs, job, number, opts) }()
				started++
				running++
			}
		}
		if running == 0 {
			break
		}
		t := <-results
		running--
		spent.add(t.Call, &dearest)
		tries = append(tries, t)
		if opts.Done != nil {
			opts.Done(t)
		}
	}
	slices.SortFunc(tries, func(a, b Try) int {
		if a.Job != b.Job {
			return a.Job - b.Job
		}
		return a.Number - b.Number
	})
	return tries, spent, stopped
}

func askOnce(ctx context.Context, jobs []Job, job, number int, opts Options) Try {
	// The error is in the call too.
	call, _ := jobs[job].Question.Ask(ctx, opts.Client, opts.Model, opts.Now)
	return Try{
		Job: job, Number: number, Call: call,
		Verdict: Judge(jobs[job].Label, call),
		Seconds: call.Finished.Sub(call.Started).Seconds(),
	}
}
