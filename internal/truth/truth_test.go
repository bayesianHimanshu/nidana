package truth

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSaveAndLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "truth")
	if err := MakeDir(dir); err != nil {
		t.Fatal(err)
	}

	want := Record{
		IncidentID: "inc-1", Fault: "some-fault", Service: "checkout", Cause: BadRelease,
		ChangeID: "CHG0030017", Team: "Checkout", Planted: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC),
	}
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "inc-1.json")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// An old file has none of these, and must still load.
	for _, field := range []string{"reverted", "harmless", "also_breaks"} {
		if strings.Contains(string(raw), field) {
			t.Errorf("the record has %q, but nothing was set:\n%s", field, raw)
		}
	}
	if got, err := Load(dir, "inc-1"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v (%v), want %+v", got, err, want)
	}

	want.Reverted, want.Harmless = want.Planted.Add(time.Hour), []string{"CHG0030016", "CHG0030018"}
	want.AlsoBreaks, want.HarmlessElsewhere = []string{"storefront"}, map[string]string{"CHG0030016": "storefront"}
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, "inc-1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v, want %+v", got, want)
	}

	for path, want := range map[string]fs.FileMode{dir: 0o700, file: 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("rights of %s = %o, want %o", path, got, want)
		}
	}

	if err := Delete(dir, "inc-1"); err != nil {
		t.Fatal(err)
	}
	if err := Delete(dir, "inc-1"); err != nil {
		t.Errorf("deleting it again: %v", err)
	}
	if _, err := Load(dir, "inc-1"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Load after Delete: %v, want fs.ErrNotExist", err)
	}
	// No temporary files are left behind.
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("%d files left (error %v), want 0", len(entries), err)
	}
}

func TestMakeDirRefusesAnOpenFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := MakeDir(dir); err == nil || !strings.Contains(err.Error(), "chmod 700") {
		t.Errorf("MakeDir = %v, want an error that says how to fix it", err)
	}
}

func TestCreateKeepsAnExistingFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x.json")
	if err := Create(file, "first"); err != nil {
		t.Fatal(err)
	}
	if err := Create(file, "second"); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Create = %v, want fs.ErrExist", err)
	}
	if raw, err := os.ReadFile(file); err != nil || string(raw) != "\"first\"\n" {
		t.Errorf("the file is %q (error %v), want the first version", raw, err)
	}
}
