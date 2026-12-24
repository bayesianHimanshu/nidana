package evidence

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

func testRun() Run {
	started := time.Date(2026, time.December, 24, 16, 30, 0, 0, time.UTC)
	return Run{
		Service:    "checkout",
		Since:      started.Add(-24 * time.Hour),
		Until:      started,
		Started:    started,
		Finished:   started.Add(time.Second),
		Collectors: []string{"changes", "owners"},
		Gaps:       []incident.Gap{{Collector: "owners", Reason: "down"}},
	}
}

func storeWith(subjects ...string) *Store {
	var s Store
	for _, subject := range subjects {
		s.Add(item(subject))
	}
	return &s
}

// readJSON decodes the file at path into v.
func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// savedSubject returns the subject of the only evidence saved in a run's folder.
func savedSubject(t *testing.T, path string) string {
	t.Helper()
	var items []incident.Evidence
	readJSON(t, filepath.Join(path, "evidence.json"), &items)
	if len(items) != 1 {
		t.Fatalf("%s has %d pieces of evidence, want 1", path, len(items))
	}
	return items[0].Fact.Subject
}

// entries returns the names of everything in dir, hidden or not.
func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func TestSave(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runs") // does not exist yet
	path, err := Save(dir, testRun(), storeWith("CHG1"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "20261224T163000Z-checkout"); path != want {
		t.Errorf("path = %s, want %s", path, want)
	}

	var got Run
	readJSON(t, filepath.Join(path, "run.json"), &got)
	if !reflect.DeepEqual(got, testRun()) {
		t.Errorf("run.json = %+v, want %+v", got, testRun())
	}
	if s := savedSubject(t, path); s != "CHG1" {
		t.Errorf("saved evidence is %s, want CHG1", s)
	}
	data, err := os.ReadFile(filepath.Join(path, "evidence.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\n    \"id\": \"E1\",") || !strings.Contains(string(data), "work_start<=x") {
		t.Errorf("evidence.json is not easy to read:\n%s", data)
	}
	if names := entries(t, dir); len(names) != 1 {
		t.Errorf("folder holds %v, want only the run", names)
	}
}

func TestSaveNothingFound(t *testing.T) {
	run := testRun()
	run.Gaps = nil
	path, err := Save(t.TempDir(), run, &Store{})
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{"run.json": `"gaps": []`, "evidence.json": "[]\n"} {
		data, err := os.ReadFile(filepath.Join(path, file))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), want) {
			t.Errorf("%s = %s, want it to contain %s", file, data, want)
		}
	}
}

func TestSaveDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	for i, wantSuffix := range []string{"checkout", "checkout-2", "checkout-3"} {
		path, err := Save(dir, testRun(), storeWith(fmt.Sprintf("CHG%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(path, "Z-"+wantSuffix) {
			t.Errorf("run %d saved as %s, want it to end in %s", i, path, wantSuffix)
		}
	}
	if s := savedSubject(t, filepath.Join(dir, "20261224T163000Z-checkout")); s != "CHG0" {
		t.Errorf("the first run now holds %s, want CHG0", s)
	}
}

// TestSaveAtOnce saves many runs with the same start time at the same moment.
// Every one must be kept, whole, in a folder of its own.
func TestSaveAtOnce(t *testing.T) {
	const runs = 20
	dir := t.TempDir()

	paths := make([]string, runs)
	errs := make([]error, runs)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range runs {
		wg.Go(func() {
			store := storeWith(fmt.Sprintf("CHG%d", i))
			<-start // closing start releases every goroutine together
			paths[i], errs[i] = Save(dir, testRun(), store)
		})
	}
	close(start)
	wg.Wait()

	seen := map[string]bool{}
	for i := range runs {
		if errs[i] != nil {
			t.Fatalf("run %d: %v", i, errs[i])
		}
		if seen[paths[i]] {
			t.Errorf("%s was given to two runs", paths[i])
		}
		seen[paths[i]] = true
		if got, want := savedSubject(t, paths[i]), fmt.Sprintf("CHG%d", i); got != want {
			t.Errorf("%s holds %s, want %s", paths[i], got, want)
		}
		var run Run
		readJSON(t, filepath.Join(paths[i], "run.json"), &run)
	}
	if names := entries(t, dir); len(names) != runs {
		t.Errorf("folder holds %d entries, want %d: %v", len(names), runs, names)
	}
}

// TestClaimReportsOtherErrors checks that only "the name is taken" is retried.
// If any error were, this would loop for ever.
func TestClaimReportsOtherErrors(t *testing.T) {
	dir := t.TempDir()
	_, err := claim(filepath.Join(dir, "not-there"), filepath.Join(dir, "run"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want one saying the folder does not exist", err)
	}
}

func TestSaveErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(file, testRun(), &Store{}); err == nil {
		t.Error("saving inside a file returned no error, want one")
	}

	dir := t.TempDir()
	run := testRun()
	run.Service = "../escape"
	if _, err := Save(dir, run, &Store{}); err == nil {
		t.Error("a service name with a path in it returned no error, want one")
	}

	// Raw that is not JSON cannot be written. Nothing may be left behind.
	bad := item("CHG1")
	bad.Raw = []byte("{")
	var s Store
	s.Add(bad)
	if _, err := Save(dir, testRun(), &s); err == nil {
		t.Error("evidence that is not JSON returned no error, want one")
	}
	if names := entries(t, dir); len(names) != 0 {
		t.Errorf("a failed save left %v behind", names)
	}
}
