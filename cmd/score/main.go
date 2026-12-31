// Command score measures how often the model finds the true cause. It asks about
// each saved run several times, exactly as "nidana explain" does, and compares the
// checked answers with what the injector planted.
//
// Usage:
//
//	score [flags] <run folder>...
//
// It exits with 0 if there is a report, however bad the score is, 1 if it failed
// or no run can be scored, and 2 if the command line was wrong.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/ask"
	"github.com/bayesianHimanshu/nidana/internal/llm"
	"github.com/bayesianHimanshu/nidana/internal/score"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

const usageLine = "Usage: score [flags] <run folder>..."

// The exit codes.
const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

// maxTries is the highest value of -n.
const maxTries = 50

func main() {
	// The first Ctrl+C stops new calls. The second cancels those under way.
	stop, stopNew := context.WithCancel(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-signals
		fmt.Fprintln(os.Stderr, "score: no new calls; waiting for those under way. Ctrl+C again cancels them.")
		stopNew()
		<-signals
		cancel()
		signal.Stop(signals) // a third one ends the program at once
	}()

	s := scorer{
		endpoint: llm.Endpoint, key: os.Getenv(ask.KeyVariable), home: os.UserHomeDir,
		git: gitState, now: time.Now, stdout: os.Stdout, stderr: os.Stderr,
	}
	os.Exit(s.run(stop, ctx, os.Args[1:]))
}

// scorer has what the program takes from outside, so that tests can replace it.
type scorer struct {
	endpoint, key  string
	home           func() (string, error)
	git            func(context.Context) (commit string, uncommitted bool, err error)
	now            func() time.Time
	stdout, stderr io.Writer
}

// options is what the command line asks for.
type options struct {
	folders       []string
	tries         int
	model         string
	maxCost       float64
	dryRun        bool
	truthDir, out string
}

func (s scorer) complain(format string, a ...any) {
	_, _ = fmt.Fprintf(s.stderr, "score: "+format+"\n", a...)
}

// run is the whole program, apart from the signals. It returns the exit code.
func (s scorer) run(stop, ctx context.Context, args []string) int {
	opts, err := s.parseArgs(args)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		s.complain("%v\n%s\nFor the flags: score -h", err, usageLine)
		return exitUsage
	}
	if !opts.dryRun && s.key == "" {
		s.complain("%s is not set; see \"Ask for the likely cause\" in the README", ask.KeyVariable)
		return exitFailed
	}

	records, err := score.LoadTruth(opts.truthDir)
	if err != nil {
		s.complain("%v", err)
		return exitFailed
	}
	jobs, refused := score.Prepare(opts.folders, records)
	if opts.dryRun || len(jobs) == 0 {
		if err := score.WriteLabels(s.stdout, jobs, refused); err != nil {
			s.complain("printing the labels: %v", err)
			return exitFailed
		}
		if len(jobs) == 0 {
			s.complain("none of these runs can be scored")
			return exitFailed
		}
		_, _ = fmt.Fprintf(s.stdout, "\nDry run: no call was made. Without -dry-run it would be %d, unless the limit of $%g comes first.\n", len(jobs)*opts.tries, opts.maxCost)
		return exitOK
	}
	return s.score(stop, ctx, opts, jobs, refused)
}

// score asks, reports and saves.
func (s scorer) score(stop, ctx context.Context, opts options, jobs []score.Job, refused []score.Refused) int {
	// Everything that can go wrong without a call comes first.
	client, err := llm.NewClient(s.endpoint, s.key)
	if err != nil {
		s.complain("%s: %v", ask.KeyVariable, err)
		return exitFailed
	}
	if err := score.CheckFolder(opts.out, opts.truthDir); err != nil {
		s.complain("%v", err)
		return exitFailed
	}
	if err := truth.MakeDir(opts.out); err != nil {
		s.complain("the folder for the scores: %v", err)
		return exitFailed
	}
	report := score.Report{
		Started: s.now().UTC(), Model: opts.model, SystemPrompt: score.HashPrompt(jobs),
		TriesPerRun: opts.tries, MaxCost: opts.maxCost, Refused: refused,
	}
	report.Commit, report.Uncommitted, err = s.git(ctx)
	if err != nil {
		s.complain("which commit is this? Run it inside the repository: %v", err)
		return exitFailed
	}

	total, done := len(jobs)*opts.tries, 0
	tries, spent, stopped := score.AskAll(stop, ctx, jobs, score.Options{
		Client: client, Model: opts.model, Tries: opts.tries, MaxCost: opts.maxCost, Now: s.now,
		Done: func(t score.Try) {
			done++
			_, _ = fmt.Fprintf(s.stderr, "%d of %d: %s, try %d: %s\n", done, total, jobs[t.Job].Folder, t.Number, t.Verdict)
		},
	})
	report.Runs, report.Spent, report.Stopped = score.NewResults(jobs, tries), spent, stopped
	report.Finished = s.now().UTC()

	// Print even if saving fails: the calls have been paid for.
	code := exitOK
	path, saveErr := report.Save(opts.out)
	if err := report.Write(s.stdout); err != nil {
		s.complain("printing the report: %v", err)
		code = exitFailed
	}
	if saveErr != nil {
		s.complain("%v", saveErr)
		return exitFailed
	}
	_, _ = fmt.Fprintf(s.stdout, "  Saved: %s\n", path)
	return code
}

// parseArgs reads the command line. If help is asked for, it prints it and returns
// flag.ErrHelp.
func (s scorer) parseArgs(args []string) (options, error) {
	home, err := s.home()
	if err != nil {
		return options{}, err
	}
	var opts options
	fs := flag.NewFlagSet("score", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // run prints the errors
	fs.Usage = func() {}
	fs.IntVar(&opts.tries, "n", 10, fmt.Sprintf("how often to ask about each run, at most %d", maxTries))
	fs.StringVar(&opts.model, "model", ask.DefaultModel, "the `model` to ask, by its name at OpenRouter")
	fs.Float64Var(&opts.maxCost, "max-cost", 0.25, "start no new call once this many `dollars` are spent;\nup to 4 calls under way can go slightly over it")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "only show what the right answer about each run is; needs no key")
	fs.StringVar(&opts.truthDir, "truth", filepath.Join(home, ".nidana-truth"), "`folder` with the true causes")
	fs.StringVar(&opts.out, "out", filepath.Join(home, ".nidana-scores"), "`folder` to save scores in; keep it away from the agent")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(s.stdout)
			_, _ = fmt.Fprintf(s.stdout, "%s\n\nFlags:\n", usageLine)
			fs.PrintDefaults()
		}
		return options{}, err
	}

	opts.folders = fs.Args()
	for _, folder := range opts.folders {
		if strings.HasPrefix(folder, "-") {
			return options{}, fmt.Errorf("unexpected %q after a run folder; flags must come before them", folder)
		}
	}
	switch {
	case len(opts.folders) == 0:
		return options{}, errors.New("no run folder given")
	case opts.tries < 1 || opts.tries > maxTries:
		return options{}, fmt.Errorf("-n must be from 1 to %d, not %d", maxTries, opts.tries)
	case strings.TrimSpace(opts.model) == "":
		return options{}, errors.New("-model must not be empty")
	case !(opts.maxCost > 0) || math.IsInf(opts.maxCost, 0): // also true for "NaN", which is a number to Go
		return options{}, fmt.Errorf("-max-cost must be more than 0, not %g", opts.maxCost)
	case opts.truthDir == "" || opts.out == "":
		return options{}, errors.New("-truth and -out must not be empty")
	}
	return opts, nil
}

// gitState returns the commit of the repository that we are in, and whether there
// are changes that are not in it.
func gitState(ctx context.Context) (commit string, uncommitted bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	head, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	if err != nil {
		return "", false, fmt.Errorf("git rev-parse: %w", err)
	}
	changes, err := exec.CommandContext(ctx, "git", "status", "--porcelain").Output()
	if err != nil {
		return "", false, fmt.Errorf("git status: %w", err)
	}
	return strings.TrimSpace(string(head)), len(changes) > 0, nil
}
