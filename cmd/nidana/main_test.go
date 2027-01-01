package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
)

var fixedNow = time.Date(2026, time.December, 24, 16, 30, 0, 0, time.UTC)

func clock() time.Time { return fixedNow }

// serve starts a server that always sends the same response, and returns its URL.
func serve(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// readRun returns the only run saved in dir.
func readRun(t *testing.T, dir string) evidence.Run {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*", "run.json"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("found runs %v (%v), want one", paths, err)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	var r evidence.Run
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestInvestigate(t *testing.T) {
	const (
		change = `{"collector": "changes", "evidence": [{"collector": "changes", "fact": {"kind": "change",
			"service_id": "checkout", "subject": "CHG1", "value": "config", "time": "2026-12-24T10:00:00Z", "end": null}}]}`
		owner = `{"collector": "owners", "evidence": [{"collector": "owners", "fact": {"kind": "owner",
			"service_id": "checkout", "subject": "Checkout", "value": "oncall@shop.example", "time": "2026-12-24T16:30:00Z", "end": null}}]}`
	)
	nothing := func(name string) string { return fmt.Sprintf(`{"collector": %q, "evidence": []}`, name) }
	failed := func(name, why string) string { return fmt.Sprintf(`{"collector": %q, "error": %q}`, name, why) }

	tests := []struct {
		name                        string
		changesStatus, ownersStatus int
		changes, owners             string
		wantCode                    int
		wantOut                     []string
		wantErr                     string // a piece of stderr; empty means nothing at all
		wantGaps                    int
	}{
		{"all answer", 200, 200, change, owner, 0, []string{"[E1] CHG1", "STILL IN PROGRESS", "[E2] Checkout, on call: oncall@shop.example"}, "", 0},
		{"all find nothing", 200, 200, nothing("changes"), nothing("owners"), 0, []string{"no changes found", "no owner set"}, "", 0},
		{"one fails", 502, 200, failed("changes", "ServiceNow is down"), owner, 0, []string{"could not check changes, because: status 502 Bad Gateway: ServiceNow is down", "[E1] Checkout"}, "", 1},
		{"all fail", 502, 504, failed("changes", "down"), failed("owners", "slow"), 1, []string{"could not check changes", "could not check the owner"}, "no collector answered", 2},
		{"unknown service", 404, 404, failed("changes", "unknown"), failed("owners", "unknown"), 1, []string{"Unknown service"}, `unknown service "checkout"`, 0},
		{"they disagree", 404, 200, failed("changes", "unknown"), owner, 0, []string{"another collector does", "[E1] Checkout"}, "", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := t.TempDir()
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), []string{
				"investigate",
				"-collector", "changes=" + serve(t, tt.changesStatus, tt.changes),
				"-collector", "owners=" + serve(t, tt.ownersStatus, tt.owners),
				"-out", out, "checkout",
			}, &stdout, &stderr, clock)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			for _, want := range append(tt.wantOut, "Saved: "+out) {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout does not contain %q:\n%s", want, &stdout)
				}
			}
			if !strings.Contains(stderr.String(), tt.wantErr) || (tt.wantErr == "" && stderr.Len() > 0) {
				t.Errorf("stderr = %q, want %q", &stderr, tt.wantErr)
			}
			// Every run is saved, whatever happened.
			saved := readRun(t, out)
			if len(saved.Gaps) != tt.wantGaps || len(saved.Collectors) != 2 || saved.ServiceUnknown != (tt.name == "unknown service") {
				t.Errorf("saved run = %+v, want %d gaps", saved, tt.wantGaps)
			}
		})
	}
}

func TestInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		cancel() // like Ctrl+C while a collector is working
		<-r.Context().Done()
	}))
	defer srv.Close()

	out := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"investigate", "-collector", "changes=" + srv.URL, "-out", out, "checkout"}, &stdout, &stderr, clock)
	if code != 1 || !strings.Contains(stdout.String(), "INTERRUPTED") || !strings.Contains(stderr.String(), "interrupted") {
		t.Errorf("code = %d, stdout:\n%s\nstderr: %s\nwant 1 and a note that it was interrupted", code, &stdout, &stderr)
	}
	if saved := readRun(t, out); !saved.Interrupted || len(saved.Gaps) != 1 {
		t.Errorf("saved run = %+v, want it interrupted with one gap", saved)
	}
}

func TestSaveFails(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	url := serve(t, 200, `{"collector": "changes", "evidence": []}`)
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"investigate", "-collector", "changes=" + url, "-out", file, "checkout"}, &stdout, &stderr, clock)
	if code != 1 || !strings.Contains(stdout.String(), "no changes found") || !strings.Contains(stderr.String(), "saving the run") {
		t.Errorf("code = %d, stdout:\n%s\nstderr: %s\nwant 1, the brief and a saving error", code, &stdout, &stderr)
	}
}

func TestWrongUsage(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"nothing", nil, "no command given"},
		{"unknown command", []string{"explode", "checkout"}, `unknown command "explode"`},
		{"no service", []string{"investigate"}, "no service given"},
		{"flag after the service", []string{"investigate", "checkout", "-window", "168h"}, `unexpected "-window" after the service name; flags must come before it`},
		{"two services", []string{"investigate", "checkout", "payments"}, `unexpected "payments"`},
		{"bad service name", []string{"investigate", "../x"}, "not a valid name"},
		{"unknown flag", []string{"investigate", "-windw", "1h", "checkout"}, "windw"},
		{"window is not a duration", []string{"investigate", "-window", "7d", "checkout"}, "window"},
		{"window is zero", []string{"investigate", "-window", "0s", "checkout"}, "at least 1s"},
		{"window is negative", []string{"investigate", "-window", "-1h", "checkout"}, "at least 1s"},
		{"until is a word", []string{"investigate", "-until", "yesterday", "checkout"}, "-until must be an RFC 3339 time"},
		{"collector without a URL", []string{"investigate", "-collector", "changes", "checkout"}, "must look like name=url"},
		{"collector with a bad URL", []string{"investigate", "-collector", "changes=localhost", "checkout"}, "must look like http://host:port"},
		{"collector twice", []string{"investigate", "-collector", "a=http://x", "-collector", "a=http://y", "checkout"}, "more than once"},
		{"empty out", []string{"investigate", "-out", "", "checkout"}, "-out must not be empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(t.Context(), tt.args, &stdout, &stderr, clock); code != 2 {
				t.Errorf("exit code = %d, want 2", code)
			}
			if !strings.Contains(stderr.String(), tt.wantErr) || !strings.Contains(stderr.String(), usageLine) {
				t.Errorf("stderr = %q, want %q and the usage line", &stderr, tt.wantErr)
			}
			if stdout.Len() > 0 {
				t.Errorf("stdout = %q, want nothing", &stdout)
			}
		})
	}
}

func TestHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"investigate", "-h"}, &stdout, &stderr, clock); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	for _, want := range []string{usageLine, "-window", "-until", "-collector name=url", "-out"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("help does not contain %q:\n%s", want, &stdout)
		}
	}
}

func TestParseArgs(t *testing.T) {
	// Defaults: the last 24 hours, in whole seconds, and all collectors.
	got, err := parseArgs([]string{"investigate", "checkout"}, nil, fixedNow.Add(750*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	r := got.request
	if r.Service != "checkout" || !r.Until.Equal(fixedNow) || !r.Since.Equal(fixedNow.Add(-24*time.Hour)) || got.out != "runs" {
		t.Errorf("defaults = %+v, want checkout, the last 24h and runs", got)
	}
	var names []string
	for _, c := range got.clients {
		names = append(names, c.Name())
	}
	if !slices.Equal(names, []string{"changes", "owners", "metrics", "logs"}) {
		t.Errorf("default collectors are wrong: %+v", got.clients)
	}

	got, err = parseArgs([]string{"investigate", "-until", "2026-12-20T05:30:00+05:30", "-window", "2h", "-collector", "a=http://x", "checkout"}, nil, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	until := time.Date(2026, time.December, 20, 0, 0, 0, 0, time.UTC)
	if r := got.request; !r.Until.Equal(until) || !r.Since.Equal(until.Add(-2*time.Hour)) {
		t.Errorf("window = %v to %v, want the 2 hours before %v", r.Since, r.Until, until)
	}
	if len(got.clients) != 1 || got.clients[0].Name() != "a" {
		t.Errorf("-collector did not replace the defaults: %+v", got.clients)
	}
}
