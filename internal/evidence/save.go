package evidence

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// Run describes one investigation. It is saved as run.json.
type Run struct {
	Service        string         `json:"service"`
	Since          time.Time      `json:"since"` // the time window that was looked at
	Until          time.Time      `json:"until"`
	Started        time.Time      `json:"started"` // when the run itself started
	Finished       time.Time      `json:"finished"`
	Collectors     []string       `json:"collectors"` // the names of the collectors asked
	Gaps           []incident.Gap `json:"gaps"`       // the ones that could not answer
	ServiceUnknown bool           `json:"service_unknown"`
	Interrupted    bool           `json:"interrupted"` // stopped by the user before every collector answered
}

// Save writes run and the evidence in store to a new folder inside dir, and
// returns the folder's path, such as runs/20261224T163000Z-checkout.
//
// It never touches an earlier run: if the name is taken, it adds -2, -3 and
// so on. The files are written to a hidden temporary folder first, which gets
// its real name only when it is complete. So a folder without a leading dot
// is always a whole run.
func Save(dir string, run Run, store *Store) (string, error) {
	// The service name becomes part of a path, so be sure it is safe.
	if err := incident.CheckServiceName(run.Service); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("saving the run: %w", err)
	}
	tmp, err := os.MkdirTemp(dir, ".unfinished-")
	if err != nil {
		return "", fmt.Errorf("saving the run: %w", err)
	}

	path, err := fill(tmp, dir, run, store)
	if err != nil {
		// Report the first problem, and any trouble cleaning up after it.
		return "", errors.Join(fmt.Errorf("saving the run: %w", err), os.RemoveAll(tmp))
	}
	return path, nil
}

// fill writes the files into tmp, then gives tmp its real name inside dir.
func fill(tmp, dir string, run Run, store *Store) (string, error) {
	// A nil slice would be written as null. "None" should be [].
	if run.Gaps == nil {
		run.Gaps = []incident.Gap{}
	}
	items := store.All()
	if items == nil {
		items = []incident.Evidence{}
	}

	if err := writeJSON(filepath.Join(tmp, "run.json"), run); err != nil {
		return "", err
	}
	if err := writeJSON(filepath.Join(tmp, "evidence.json"), items); err != nil {
		return "", err
	}
	name := run.Started.UTC().Format("20060102T150405Z") + "-" + run.Service
	return claim(tmp, filepath.Join(dir, name))
}

// claim renames tmp to path, or to path-2, path-3 and so on if that is taken.
// It returns the name it got.
//
// It does not look first whether a name is free, because another run could
// take it between the look and the rename. It just tries. A rename onto a
// folder that has files in it always fails, so of several runs trying the
// same name only one can win, and the others move on to the next.
func claim(tmp, path string) (string, error) {
	target := path
	for n := 2; ; n++ {
		err := os.Rename(tmp, target)
		if err == nil {
			return target, nil
		}
		// ErrExist covers both "exists" and "folder not empty". Trying another
		// name would not help with any other problem.
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		target = fmt.Sprintf("%s-%d", path, n)
	}
}

// writeJSON writes v to a new file as indented JSON.
func writeJSON(path string, v any) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	// Closing can fail too, for example on a full disk, so check both.
	return errors.Join(encode(f, v), f.Close())
}

// encode writes v to w as indented JSON.
func encode(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false) // keep < and > readable in queries
	return enc.Encode(v)
}
