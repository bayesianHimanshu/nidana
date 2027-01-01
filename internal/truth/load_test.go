package truth

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLoadAll(t *testing.T) {
	dir := t.TempDir()
	planted := time.Date(2026, time.December, 24, 16, 0, 0, 0, time.UTC)
	good := Record{IncidentID: "inc-1", Service: "catalog", ChangeID: "CHG7", Planted: planted}
	second := good
	second.IncidentID, second.Reverted = "inc-2", planted.Add(time.Hour)
	for _, r := range []Record{second, good} {
		if err := Save(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	// Neither of these is a record.
	for _, name := range []string{ActiveFile, ".unfinished-1"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := LoadAll(dir)
	if err != nil || len(got) != 2 || !reflect.DeepEqual(got, []Record{good, second}) {
		t.Errorf("records = %+v (%v), want both in order", got, err)
	}

	backwards := second
	backwards.IncidentID, backwards.Reverted = "inc-3", planted.Add(-time.Hour)
	for name, content := range map[string]Record{
		"inc-3": backwards,
		"inc-4": {IncidentID: "inc-4"},
		"inc-5": good, // another ID than its name
	} {
		file := filepath.Join(dir, name+".json")
		if err := Create(file, content); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadAll(dir); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err = %v, want that it is not complete", name, err)
		}
		if err := Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LoadAll(filepath.Join(dir, "nowhere")); err == nil {
		t.Error("no error for a folder that does not exist")
	}
}
