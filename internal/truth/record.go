package truth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CauseKind is the kind of thing that caused an incident.
type CauseKind string

// BadRelease means that new code was deployed, and the code is wrong.
const BadRelease CauseKind = "bad release"

// Record is the true cause of one planted incident.
type Record struct {
	IncidentID string    `json:"incident_id"`
	Fault      string    `json:"fault"`   // the name the injector knows it by
	Service    string    `json:"service"` // the service that causes the incident
	Cause      CauseKind `json:"cause"`
	ChangeID   string    `json:"change_id"` // the change that did it, such as CHG0030017
	Team       string    `json:"team"`      // the team that should act
	// AlsoBreaks are the other services that fail because of it. Most faults have
	// none, and old files neither.
	AlsoBreaks []string `json:"also_breaks,omitempty"`
	// Harmless has the numbers of changes that we made up around it, in which
	// nothing really changed. Most faults have none, and old files neither.
	Harmless []string `json:"harmless,omitempty"`
	// HarmlessElsewhere has the service of each harmless change that is not one of
	// Service, by its number.
	HarmlessElsewhere map[string]string `json:"harmless_elsewhere,omitempty"`
	Planted           time.Time         `json:"planted"`
	// Reverted is when the injector knew that the fault was gone. It is zero,
	// and left out of the JSON, while the fault is planted.
	Reverted time.Time `json:"reverted,omitzero"`
}

// Save writes r to its own file in dir, and replaces an earlier version of it.
func Save(dir string, r Record) error {
	return Replace(path(dir, r.IncidentID), r)
}

// Load reads the record of one incident. If there is none, errors.Is(err,
// fs.ErrNotExist) is true.
func Load(dir, incidentID string) (Record, error) {
	raw, err := os.ReadFile(path(dir, incidentID))
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(raw, &r); err != nil {
		return Record{}, fmt.Errorf("reading %s: %w", path(dir, incidentID), err)
	}
	return r, nil
}

// Delete removes the record of an incident that never really happened. It is no
// error if there is none.
func Delete(dir, incidentID string) error {
	return Remove(path(dir, incidentID))
}

func path(dir, incidentID string) string {
	return filepath.Join(dir, incidentID+".json")
}

// ActiveFile is the injector's own file in the folder of the true causes. It is
// there while a fault is planted, or half planted.
const ActiveFile = "active.json"

// LoadAll reads the record of every incident in dir, in the order of their IDs. A
// file that is not a complete record is an error: leaving it out would hide an
// incident.
func LoadAll(dir string) ([]Record, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var records []Record
	for _, e := range entries {
		id, isJSON := strings.CutSuffix(e.Name(), ".json")
		if !isJSON || e.Name() == ActiveFile {
			continue
		}
		r, err := Load(dir, id)
		if err != nil {
			return nil, err
		}
		if r.IncidentID != id || r.Service == "" || r.ChangeID == "" || r.Planted.IsZero() ||
			!r.Reverted.IsZero() && r.Reverted.Before(r.Planted) {
			return nil, fmt.Errorf("%s is not a complete record of an incident", path(dir, id))
		}
		records = append(records, r)
	}
	return records, nil
}
