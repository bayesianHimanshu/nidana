package evidence

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

func savedRun(t *testing.T) string {
	t.Helper()
	var s Store
	for _, team := range []string{"Checkout", "Payments"} {
		s.Add(incident.Evidence{Raw: []byte(`{"x":"<y>"}`), Fact: incident.Fact{
			Kind: incident.FactOwner, ServiceID: "checkout", Subject: team, Time: time.Date(2026, 12, 24, 16, 0, 0, 0, time.UTC),
		}})
	}
	folder, err := Save(t.TempDir(), testRun(), &s)
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

func TestLoad(t *testing.T) {
	run, items, err := Load(savedRun(t))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(run, testRun()) {
		t.Errorf("run = %+v, want what was saved", run)
	}
	if len(items) != 2 || items[0].ID != "E1" || items[1].ID != "E2" || items[1].Fact.Subject != "Payments" {
		t.Errorf("items = %+v, want what was saved", items)
	}
}

// Runs saved before step 15 have no range for a change without a time.
func TestLoadOldOnset(t *testing.T) {
	const fact = `[{"id":"E1","fact":{"kind":"metric","service_id":"checkout","subject":"failed_calls_per_second","time":"2026-12-24T16:00:00Z",
		"metric":{"of":{"target":"stock","outcome":"timed out"},"unit":"per_second","now":{"from":0.4,"to":0.4},"missing":"",
		"usual":{"median":{"from":0.3,"to":0.3},"lowest":{"from":0,"to":0},"highest":{"from":0.5,"to":0.5}},"earlier":11,
		"onset":{"between":null,"unknown":"too_few_values","before":null}}}}]`
	folder := savedRun(t)
	if err := os.WriteFile(filepath.Join(folder, "evidence.json"), []byte(fact), 0o600); err != nil {
		t.Fatal(err)
	}
	_, items, err := Load(folder)
	if err != nil {
		t.Fatal(err)
	}
	if m := items[0].Fact.Metric; !m.UsualIsMixed() || m.Onset.Before != nil || m.Onset.BeforeValues != 0 {
		t.Errorf("got %+v with %+v", m, m.Onset)
	}
}

func TestLoadRefuses(t *testing.T) {
	tests := []struct {
		name, file, from, to string
		want                 string
	}{
		{"the same ID twice", "evidence.json", `"E2"`, `"E1"`, `"E1" is there twice`},
		{"no ID", "evidence.json", `"E2"`, `""`, "not an ID"},
		{"a strange ID", "evidence.json", `"E2"`, `"E2, E3"`, "not an ID"},
		{"another service", "evidence.json", `"service_id": "checkout"`, `"service_id": "payments"`, `about service "payments"`},
		{"an unknown kind", "evidence.json", `"kind": "owner"`, `"kind": "rumour"`, `unknown kind of fact "rumour"`},
		{"a state without its times", "evidence.json", `"kind": "owner"`, `"kind": "state"`, `"state" is set: false`},
		{"a log without its times", "evidence.json", `"kind": "owner"`, `"kind": "log"`, `"log" is set: false`},
		{"broken evidence", "evidence.json", `[`, `{`, "evidence.json"},
		{"broken run", "run.json", `{`, `[`, "run.json"},
		{"a bad service name", "run.json", `"checkout"`, `"../x"`, "not a valid name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			folder := savedRun(t)
			path := filepath.Join(folder, tt.file)
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			changed := strings.Replace(string(raw), tt.from, tt.to, 1)
			if changed == string(raw) {
				t.Fatalf("%q is not in the file", tt.from)
			}
			if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := Load(folder); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}

	if _, _, err := Load(t.TempDir()); err == nil {
		t.Error("an empty folder was read as a run")
	}
}

func TestLoadRefusesLargeFile(t *testing.T) {
	folder := savedRun(t)
	if err := os.Truncate(filepath.Join(folder, "evidence.json"), maxFile+1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(folder); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("err = %v, want that the file is too large", err)
	}
}

func TestAddFile(t *testing.T) {
	folder := savedRun(t)
	for i, want := range []string{"answer.json", "answer-2.json", "answer-3.json"} {
		path, err := AddFile(folder, "answer", i)
		if err != nil {
			t.Fatal(err)
		}
		if path != filepath.Join(folder, want) {
			t.Errorf("path = %s, want %s", path, want)
		}
	}
	// The earlier files are as they were, and no temporary file is left.
	for i, name := range []string{"answer.json", "answer-2.json", "answer-3.json"} {
		var got int
		readJSON(t, filepath.Join(folder, name), &got)
		if got != i {
			t.Errorf("%s = %d, want %d", name, got, i)
		}
	}
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != 5 {
		t.Errorf("the folder has %d files (%v), want 5", len(entries), err)
	}
	info, err := os.Stat(filepath.Join(folder, "answer.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("rights = %v (%v), want only the owner", info.Mode(), err)
	}

	if _, err := AddFile(filepath.Join(folder, "nowhere"), "answer", 1); err == nil {
		t.Error("no error for a folder that does not exist")
	}
}
