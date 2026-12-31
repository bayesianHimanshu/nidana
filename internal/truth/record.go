package truth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	Planted    time.Time `json:"planted"`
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
