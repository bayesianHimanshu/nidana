package score

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// minFault is how long a fault must have been there before a run about it counts.
// The numbers for "now" cover 5 minutes, so before that they are partly from
// before the fault.
const minFault = 5 * time.Minute

// Kind says what the right answer about a run is.
type Kind string

// The kinds of run.
const (
	Faulty  Kind = "faulty"  // it ends while a fault was planted
	Healthy Kind = "healthy" // we planted nothing in its window; something else can still be wrong
)

// Label is the right answer about one run.
type Label struct {
	Kind     Kind          `json:"kind"`
	Incident *truth.Record `json:"incident"` // null for a healthy run
	// TrueChange is the evidence ID of the change that did it, such as "E1". IDs
	// belong to one run, so unlike a change number it cannot mean another change.
	// It is empty if the change is not in the evidence, which only a run with
	// Elsewhere can have.
	TrueChange string `json:"true_change"`
	// Elsewhere means that the run is about a service that the fault breaks too, and
	// not about the one that causes it.
	Elsewhere bool `json:"elsewhere"`
}

// canBeRight reports whether there is a right answer that the evidence allows.
func (l Label) canBeRight() bool { return l.Kind == Healthy || l.TrueChange != "" }

// LoadTruth reads the true causes in dir. It returns an error if they are not
// complete, because every incident it misses would make a run look healthy.
func LoadTruth(dir string) ([]truth.Record, error) {
	records, err := truth.LoadAll(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("there is no folder %s; without the true causes, every run would look healthy", dir)
	}
	if err != nil {
		return nil, fmt.Errorf("reading the true causes: %w", err)
	}

	// A fault gets its record only when it is fully planted. If planting crashed,
	// the injector's own file is all there is.
	raw, err := os.ReadFile(filepath.Join(dir, truth.ActiveFile))
	if errors.Is(err, fs.ErrNotExist) {
		return records, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the true causes: %w", err)
	}
	var active struct {
		Truth truth.Record `json:"truth"`
	}
	if err := json.Unmarshal(raw, &active); err != nil {
		return nil, fmt.Errorf("reading %s: %w", truth.ActiveFile, err)
	}
	if !slices.ContainsFunc(records, func(r truth.Record) bool { return r.IncidentID == active.Truth.IncidentID }) {
		return nil, errors.New("a fault is being planted, or planting it crashed, so its time is not known; run: go run ./cmd/injector revert")
	}
	return records, nil
}

// LabelRun works out the right answer about a run. An error says why the run
// cannot be scored.
func LabelRun(run evidence.Run, items []incident.Evidence, records []truth.Record) (Label, error) {
	if run.Until.After(run.Finished) {
		return Label{}, errors.New("its window ends after the run was made, so it has not seen all of it")
	}

	var during *truth.Record
	for _, r := range records {
		over := !r.Reverted.IsZero()
		if r.Planted.After(run.Until) || over && r.Reverted.Before(run.Since) {
			continue // the window does not touch this fault
		}
		if over && !run.Until.Before(r.Reverted) {
			return Label{}, fmt.Errorf("its window includes a fault that was already over (%s)", r.IncidentID)
		}
		during = &r
	}

	if during == nil {
		// The check never lets "nothing wrong" stand for such a run, so no
		// answer could be right.
		if run.Interrupted || len(run.Gaps) > 0 {
			return Label{}, errors.New("nothing was planted, but the run is incomplete, so \"nothing wrong\" could never be the answer")
		}
		return Label{Kind: Healthy}, nil
	}

	r := *during
	elsewhere := run.Service != r.Service
	switch {
	case elsewhere && !slices.Contains(r.AlsoBreaks, run.Service):
		return Label{}, fmt.Errorf("it is about %s, but the fault was in %s (%s)", run.Service, r.Service, r.IncidentID)
	case run.Until.Before(r.Planted.Add(minFault)):
		return Label{}, fmt.Errorf("it ends too soon after the fault was planted: %s, and it takes %s (%s)", run.Until.Sub(r.Planted), minFault, r.IncidentID)
	case !r.Reverted.IsZero() && !run.Finished.Before(r.Reverted):
		return Label{}, fmt.Errorf("it was made after the fault was reverted, when its change record was gone (%s)", r.IncidentID)
	}
	// Numbers are used again, so the time must match too. The injector writes the
	// same time into the change record and the true cause.
	i := slices.IndexFunc(items, func(e incident.Evidence) bool {
		return e.Fact.Kind == incident.FactChange && e.Fact.Subject == r.ChangeID && e.Fact.Time.Equal(r.Planted)
	})
	if i < 0 && elsewhere {
		return Label{Kind: Faulty, Incident: &r, Elsewhere: true}, nil
	}
	if i < 0 {
		return Label{}, fmt.Errorf("the change that caused the fault is not in its evidence, so no answer could name it (%s)", r.IncidentID)
	}
	return Label{Kind: Faulty, Incident: &r, TrueChange: items[i].ID, Elsewhere: elsewhere}, nil
}
