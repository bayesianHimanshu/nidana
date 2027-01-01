package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

const changesURL = "/api/now/table/change_request"

// newExtraServer returns fakesnow's handler and the path of its file with extra
// changes, which does not exist yet.
func newExtraServer(t *testing.T) (h http.Handler, file string) {
	t.Helper()
	tables, err := load(seedJSON, fixedNow)
	if err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(t.TempDir(), "changes.json")
	s := &server{tables: tables, extraChanges: file, log: slog.New(slog.DiscardHandler)}
	return s.routes(), file
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestExtraChanges adds a file, changes it and deletes it, all while the same
// server runs.
func TestExtraChanges(t *testing.T) {
	h, file := newExtraServer(t)

	count := func(want string) {
		t.Helper()
		rec := get(t, h, http.MethodGet, changesURL)
		if got := rec.Header().Get("X-Total-Count"); rec.Code != http.StatusOK || got != want {
			t.Fatalf("status %d with %s changes, want 200 with %s; body: %s", rec.Code, got, want, rec.Body)
		}
	}
	count("16") // no file

	// Times in another zone and with fractions must come out in UTC and whole seconds.
	started := time.Date(2026, time.December, 24, 15, 30, 10, 900_000_000, time.FixedZone("", 5*60*60+30*60))
	raw, err := json.Marshal([]incident.Change{{
		ID: "CHG0030017", ServiceID: "checkout", Kind: incident.ChangeRelease,
		Started: started, Finished: started.Add(25 * time.Second),
		Commit: strings.Repeat("ab", 20), Summary: "Made-up change",
	}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, string(raw))
	count("17")

	rec := get(t, h, http.MethodGet, changesURL+q("sysparm_query", "number=CHG0030017"))
	var list listResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Result) != 1 {
		t.Fatalf("got %d records (error %v), want 1; body: %s", len(list.Result), err, rec.Body)
	}
	got := list.Result[0]
	for field, want := range map[string]string{
		"category":          "release",
		"start_date":        "2026-12-24 10:00:10",
		"end_date":          "2026-12-24 10:30:10",
		"work_start":        "2026-12-24 10:00:10",
		"work_end":          "2026-12-24 10:00:35",
		"u_git_commit":      strings.Repeat("ab", 20),
		"short_description": "Made-up change",
	} {
		if got[field] != want {
			t.Errorf("%s = %q, want %q", field, got[field], want)
		}
	}

	// It is there by its sys_id too.
	if rec := get(t, h, http.MethodGet, changesURL+"/"+sysID("change_request", "CHG0030017")); rec.Code != http.StatusOK {
		t.Errorf("by sys_id: status %d, want 200", rec.Code)
	}

	writeFile(t, file, "[]")
	count("16")
	writeFile(t, file, string(raw))
	count("17")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	count("16")
}

// TestLaterChange adds a change from the future. It is there, but nobody who asks
// like the changes collector sees it before its time.
func TestLaterChange(t *testing.T) {
	h, file := newExtraServer(t)
	started := time.Now().Add(4 * time.Minute).UTC().Truncate(time.Second)
	raw, err := json.Marshal([]incident.Change{{
		ID: "CHG0030017", ServiceID: "checkout", Kind: incident.ChangeConfig,
		Started: started, Finished: started.Add(time.Second), Commit: "abc", Summary: "Made-up change",
	}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, string(raw))
	for until, want := range map[time.Time]bool{started.Add(-time.Second): false, started: true} {
		rec := get(t, h, http.MethodGet, changesURL+q("sysparm_query",
			"cmdb_ci="+sysID("cmdb_ci_service", "checkout")+"^work_start<="+until.Format(snowTime)))
		if found := strings.Contains(rec.Body.String(), "CHG0030017"); rec.Code != http.StatusOK || found != want {
			t.Errorf("until %s: status %d, found %v, want %v", until, rec.Code, found, want)
		}
	}
}

func TestExtraChangesBroken(t *testing.T) {
	const good = `{"ID":"CHG0030017","ServiceID":"checkout","Kind":"release",` +
		`"Started":"2026-12-24T10:00:00Z","Finished":"2026-12-24T10:01:00Z","Commit":"abc","Summary":"x"}`
	with := func(old, replacement string) string { return "[" + strings.Replace(good, old, replacement, 1) + "]" }

	tests := []struct {
		name, content, want string
	}{
		{"empty", "", "EOF"},
		{"cut off", "[" + good, "unexpected EOF"},
		{"null", "null", "not null"},
		{"something after the list", "[" + good + "] []", "after the list"},
		{"unknown field", with(`"Summary"`, `"Note"`), `unknown field \"Note\"`},
		{"bad number", with("CHG0030017", "17"), "does not look like"},
		{"number of a seeded change", with("CHG0030017", "CHG0030016"), "CHG0030016 is used already"},
		{"the same number twice", "[" + good + "," + good + "]", "CHG0030017 is used already"},
		{"unknown service", with(`"checkout"`, `"nope"`), "does not exist"},
		{"unknown kind", with(`"release"`, `"hotfix"`), "hotfix"},
		{"no end", with(`"Finished":"2026-12-24T10:01:00Z",`, ""), "must both be set"},
		{"ends before it starts", with("10:01:00", "09:59:00"), "finished before it started"},
		{"no summary", with(`"x"`, `""`), "Summary is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, file := newExtraServer(t)
			writeFile(t, file, tt.content)
			rec := get(t, h, http.MethodGet, changesURL)
			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), tt.want) {
				t.Errorf("status %d, body %s; want 500 with %q", rec.Code, rec.Body, tt.want)
			}
			// The other tables do not need the file.
			if rec := get(t, h, http.MethodGet, "/api/now/table/cmdb_ci_service"); rec.Code != http.StatusOK {
				t.Errorf("services: status %d, want 200", rec.Code)
			}
		})
	}

	// A file that is there but cannot be read is an error too, such as a folder.
	h, file := newExtraServer(t)
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	if rec := get(t, h, http.MethodGet, changesURL); rec.Code != http.StatusInternalServerError {
		t.Errorf("a folder in place of the file: status %d, want 500", rec.Code)
	}
}

// TestExtraChangesReadOnly checks that the file opens no way to write.
func TestExtraChangesReadOnly(t *testing.T) {
	h, _ := newExtraServer(t)
	if rec := get(t, h, http.MethodPost, changesURL); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: status %d, want 405", rec.Code)
	}
}
