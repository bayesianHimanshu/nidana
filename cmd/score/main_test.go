package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/score"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

const testKey = "sk-or-v1-made-up-key"

// A made-up fault in the catalog lasts from 12:00 to 14:00.
var planted = time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)

// lab is a home folder with a true cause, two runs and a server that answers.
type lab struct {
	scorer
	home            string
	faulty, healthy string // run folders
	stdout, stderr  bytes.Buffer
	calls           atomic.Int64
}

func newLab(t *testing.T, h http.HandlerFunc) *lab {
	t.Helper()
	l := &lab{home: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.calls.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)

	if err := truth.MakeDir(filepath.Join(l.home, ".nidana-truth")); err != nil {
		t.Fatal(err)
	}
	if err := truth.Save(filepath.Join(l.home, ".nidana-truth"), truth.Record{
		IncidentID: "inc-1", Fault: "made-up", Service: "catalog", ChangeID: "CHG7", Planted: planted, Reverted: planted.Add(2 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	l.faulty = l.saveRun(t, planted.Add(-time.Hour), planted.Add(time.Hour))
	l.healthy = l.saveRun(t, planted.Add(3*time.Hour), planted.Add(4*time.Hour))
	l.scorer = scorer{
		endpoint: srv.URL, key: testKey, now: time.Now, stdout: &l.stdout, stderr: &l.stderr,
		home: func() (string, error) { return l.home, nil },
		git:  func(context.Context) (string, bool, error) { return "0a1b2c3", true, nil },
	}
	return l
}

func (l *lab) saveRun(t *testing.T, since, until time.Time) string {
	t.Helper()
	var store evidence.Store
	store.Add(incident.Evidence{Fact: incident.Fact{Kind: incident.FactChange, ServiceID: "catalog", Subject: "CHG7", Value: "config", Time: planted}})
	folder, err := evidence.Save(filepath.Join(l.home, "runs"), evidence.Run{
		Service: "catalog", Since: since, Until: until, Started: until, Finished: until.Add(time.Second), Collectors: []string{"changes"},
	}, &store)
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

// saved returns the scores that were saved.
func (l *lab) saved(t *testing.T) []score.Report {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(l.home, ".nidana-scores", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reports []score.Report
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var r score.Report
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		reports = append(reports, r)
	}
	return reports
}

// suspectsE1 answers that the change E1 did it.
func suspectsE1(w http.ResponseWriter, _ *http.Request) {
	const content = `{"outcome":"likely_cause","summary":"It changed.","claims":[{"text":"It changed.","evidence":["E1"]}],` +
		`"suspected_change":"E1","confidence":"high","could_not_check":[],"next_check":"Look."}`
	_, _ = fmt.Fprintf(w, `{"model":"m","choices":[{"finish_reason":"stop","message":{"content":%q}}],"usage":{"prompt_tokens":9,"completion_tokens":4,"cost":0.001}}`, content)
}

func TestScore(t *testing.T) {
	l := newLab(t, suspectsE1)
	if code := l.run(t.Context(), t.Context(), []string{"-n", "3", l.faulty, l.healthy, "nowhere"}); code != 0 {
		t.Fatalf("exit code = %d, stderr:\n%s", code, &l.stderr)
	}
	for _, want := range []string{"right: 3 of 3 answers", "right: 0 of 3 answers", "false alarm: 3,", "Refused runs: 1", "3 with high confidence", "Total: $0.0060 for 6 calls", "Saved: " + l.home} {
		if !strings.Contains(l.stdout.String(), want) {
			t.Errorf("stdout does not contain %q:\n%s", want, &l.stdout)
		}
	}
	if !strings.Contains(l.stderr.String(), "6 of 6: ") {
		t.Errorf("stderr does not show the progress:\n%s", &l.stderr)
	}
	reports := l.saved(t)
	if len(reports) != 1 || len(reports[0].Runs) != 2 || len(reports[0].Runs[0].Tries) != 3 || reports[0].Commit != "0a1b2c3" || !reports[0].Uncommitted {
		t.Errorf("saved = %+v, want one complete report", reports)
	}
	// The folders of the runs must not learn the true cause.
	for _, folder := range []string{l.faulty, l.healthy} {
		if entries, err := os.ReadDir(folder); err != nil || len(entries) != 2 {
			t.Errorf("%s has %d files (%v), want the 2 it had", folder, len(entries), err)
		}
	}
}

func TestDryRun(t *testing.T) {
	l := newLab(t, suspectsE1)
	l.key = "" // it needs none
	code := l.run(t.Context(), t.Context(), []string{"-dry-run", l.faulty, l.healthy, "nowhere"})
	if code != 0 || l.calls.Load() != 0 || len(l.saved(t)) != 0 {
		t.Errorf("code = %d, %d calls, %d saved; want 0 and nothing", code, l.calls.Load(), len(l.saved(t)))
	}
	for _, want := range []string{l.faulty + "\n  faulty: catalog, the true change is [E1] CHG7", l.healthy + "\n  healthy: catalog", "we planted nothing. Something else can have been wrong.\n\nRefused runs: 1", "nowhere\n    reading the run", "it would be 20"} {
		if !strings.Contains(l.stdout.String(), want) {
			t.Errorf("stdout does not contain %q:\n%s", want, &l.stdout)
		}
	}
	if _, err := os.Stat(filepath.Join(l.home, ".nidana-scores")); err == nil {
		t.Error("a dry run made the folder for the scores")
	}
}

// TestCtrlC stops during the first calls. What came back is reported and saved.
func TestCtrlC(t *testing.T) {
	stop, stopNow := context.WithCancel(t.Context())
	l := newLab(t, func(w http.ResponseWriter, r *http.Request) {
		stopNow()
		suspectsE1(w, r)
	})
	code := l.run(stop, t.Context(), []string{"-n", "50", l.faulty})
	if code != 0 || !strings.Contains(l.stdout.String(), "STOPPED EARLY: it was interrupted") || l.calls.Load() > 4 {
		t.Errorf("code = %d after %d calls, stdout:\n%s", code, l.calls.Load(), &l.stdout)
	}
	if reports := l.saved(t); len(reports) != 1 || len(reports[0].Runs[0].Tries) != int(l.calls.Load()) || reports[0].Stopped == "" {
		t.Errorf("saved = %+v, want what came back", reports)
	}
}

// TestFailedCalls has a server that refuses the key, and repeats it.
func TestFailedCalls(t *testing.T) {
	l := newLab(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"bad key `+testKey+`"}}`)
	})
	code := l.run(t.Context(), t.Context(), []string{l.faulty})
	if code != 0 || !strings.Contains(l.stdout.String(), "calls that failed: 6") || !strings.Contains(l.stdout.String(), "STOPPED EARLY: too many calls") {
		t.Errorf("code = %d, stdout:\n%s\nwant 6 failed calls", code, &l.stdout)
	}
	raw, err := json.Marshal(l.saved(t))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(l.stdout.String()+l.stderr.String()+string(raw), testKey) {
		t.Error("the key is shown or saved")
	}
}

// TestStopsBeforeCalling has everything that must be found out before a call.
func TestStopsBeforeCalling(t *testing.T) {
	tests := []struct {
		name     string
		change   func(*lab)
		args     []string // the faulty run is added
		wantCode int
		wantErr  string
	}{
		{"no key", func(l *lab) { l.key = "" }, nil, 1, "OPENROUTER_API_KEY is not set"},
		{"no such truth folder", nil, []string{"-truth", "/nowhere"}, 1, "every run would look healthy"},
		{"no run can be scored", func(l *lab) { l.faulty = "nowhere" }, nil, 1, "none of these runs"},
		{"scores into a repository", nil, []string{"-out", "."}, 1, "Git repository"},
		{"the folder is open to others", func(l *lab) { _ = os.Mkdir(filepath.Join(l.home, ".nidana-scores"), 0o755) }, nil, 1, "others can open"},
		{"no commit", func(l *lab) {
			l.git = func(context.Context) (string, bool, error) { return "", false, errors.New("no git") }
		}, nil, 1, "which commit is this"},
		{"no tries", nil, []string{"-n", "0"}, 2, "-n must be from 1 to 50"},
		{"too many tries", nil, []string{"-n", "51"}, 2, "-n must be from 1 to 50"},
		{"no money", nil, []string{"-max-cost", "0"}, 2, "-max-cost"},
		{"money that is no number", nil, []string{"-max-cost", "NaN"}, 2, "-max-cost"},
		{"endless money", nil, []string{"-max-cost", "Inf"}, 2, "-max-cost"},
		{"empty model", nil, []string{"-model", ""}, 2, "-model"},
		{"a flag after the runs", nil, []string{"runs/x", "-dry-run"}, 2, `unexpected "-dry-run"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := newLab(t, suspectsE1)
			if tt.change != nil {
				tt.change(l)
			}
			code := l.run(t.Context(), t.Context(), append(tt.args, l.faulty))
			if code != tt.wantCode || !strings.Contains(l.stderr.String(), tt.wantErr) || l.calls.Load() != 0 {
				t.Errorf("code = %d, %d calls, stderr:\n%s\nwant %d, no calls and %q", code, l.calls.Load(), &l.stderr, tt.wantCode, tt.wantErr)
			}
		})
	}
	l := newLab(t, suspectsE1)
	if code := l.run(t.Context(), t.Context(), nil); code != 2 || !strings.Contains(l.stderr.String(), usageLine) {
		t.Errorf("no runs: code = %d, stderr = %q; want 2 and the usage", code, &l.stderr)
	}
}

func TestHelp(t *testing.T) {
	l := newLab(t, suspectsE1)
	if code := l.run(t.Context(), t.Context(), []string{"-h"}); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	for _, want := range []string{usageLine, "-n int", "-max-cost", "slightly over", "-dry-run", "-truth", "-out"} {
		if !strings.Contains(l.stdout.String(), want) {
			t.Errorf("the help does not contain %q:\n%s", want, &l.stdout)
		}
	}
}

func TestGitState(t *testing.T) {
	commit, _, err := gitState(t.Context())
	if err != nil || len(commit) != 40 {
		t.Errorf("commit = %q (%v), want 40 characters", commit, err)
	}
	t.Chdir(t.TempDir())
	if _, _, err := gitState(t.Context()); err == nil {
		t.Error("no error outside a repository")
	}
}
