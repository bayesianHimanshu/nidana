package evidence

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// maxFile is the most we read of one saved file. Real ones are under 100 KB.
const maxFile = 10 << 20

// evidenceID matches the IDs that a Store gives out.
var evidenceID = regexp.MustCompile(`^E[1-9][0-9]*$`)

// Load reads the run that Save wrote to folder. Anyone can edit the files, so it
// checks what others rely on: that each ID is there once, and that no fact
// contradicts itself.
func Load(folder string) (Run, []incident.Evidence, error) {
	var run Run
	if err := readFile(filepath.Join(folder, "run.json"), &run); err != nil {
		return Run{}, nil, fmt.Errorf("reading the run: %w", err)
	}
	if err := incident.CheckServiceName(run.Service); err != nil {
		return Run{}, nil, fmt.Errorf("reading the run: %w", err)
	}

	var items []incident.Evidence
	if err := readFile(filepath.Join(folder, "evidence.json"), &items); err != nil {
		return Run{}, nil, fmt.Errorf("reading the evidence: %w", err)
	}
	seen := map[string]bool{}
	for _, e := range items {
		if err := checkItem(e, run.Service); err != nil {
			return Run{}, nil, fmt.Errorf("reading the evidence: %q: %w", e.ID, err)
		}
		if seen[e.ID] {
			return Run{}, nil, fmt.Errorf("reading the evidence: %q is there twice", e.ID)
		}
		seen[e.ID] = true
	}
	return run, items, nil
}

func checkItem(e incident.Evidence, service string) error {
	if !evidenceID.MatchString(e.ID) {
		return errors.New("not an ID that a run can have")
	}
	if e.Fact.ServiceID != service {
		return fmt.Errorf("it is about service %q, not %q", e.Fact.ServiceID, service)
	}
	switch e.Fact.Kind {
	case incident.FactChange, incident.FactOwner, incident.FactState, incident.FactMetric, incident.FactLog:
		return e.Fact.Check()
	}
	return fmt.Errorf("unknown kind of fact %q", e.Fact.Kind)
}

// readFile decodes a JSON file into v.
func readFile(path string, v any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }() // only read, so closing cannot lose anything

	raw, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return err
	}
	if len(raw) > maxFile {
		return fmt.Errorf("%s is larger than %d bytes", path, maxFile)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// AddFile writes v as JSON to a new file in the folder of a run, and returns its
// path, such as <folder>/<name>.json. It never changes a file that is there: if
// the name is taken, it adds -2, -3 and so on. Only the owner can read the file.
func AddFile(folder, name string, v any) (string, error) {
	path, err := addFile(folder, name, v)
	if err != nil {
		return "", fmt.Errorf("adding a file to the run: %w", err)
	}
	return path, nil
}

func addFile(folder, name string, v any) (string, error) {
	// As in Save, the file gets its real name only when it is complete.
	tmp, err := os.CreateTemp(folder, ".unfinished-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := errors.Join(encode(tmp, v), tmp.Close()); err != nil {
		return "", err
	}

	target := name
	for n := 2; ; n++ {
		path := filepath.Join(folder, target+".json")
		// Link gives the file a second name. Unlike Rename, it fails if that
		// name is taken, so it can never replace a file.
		err := os.Link(tmp.Name(), path)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		target = fmt.Sprintf("%s-%d", name, n)
	}
}
