package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// extraPlanned is how long an extra change was planned to take. The file has
// only the real times. Most releases in data.json are planned for 30 minutes too.
const extraPlanned = 30 * time.Minute

// changeNumber matches the numbers ServiceNow gives to changes.
var changeNumber = regexp.MustCompile(`^CHG[0-9]{7}$`)

// changesWithExtra returns the change_request table with the changes in
// s.extraChanges added. That file is a JSON list of incident.Change. No path or
// no file means no extra changes, and everything else that is wrong is an error.
//
// It returns a new table and leaves s.tables as it is, because other requests
// may be reading that at the same time.
func (s *server) changesWithExtra() (*table, error) {
	seeded, path := s.tables["change_request"], s.extraChanges
	if path == "" {
		return seeded, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return seeded, nil
	}
	if err != nil {
		return nil, fmt.Errorf("extra changes: %w", err)
	}
	changes, err := parseExtra(raw)
	if err != nil {
		return nil, fmt.Errorf("extra changes: %s: %w", path, err)
	}

	merged := *seeded // a copy, so that setting records does not change seeded
	merged.records = slices.Clone(seeded.records)
	for i, c := range changes {
		rec, err := s.extraRecord(c, merged.records)
		if err != nil {
			return nil, fmt.Errorf("extra changes: %s: change %d: %w", path, i+1, err)
		}
		merged.records = append(merged.records, rec)
	}
	return &merged, nil
}

// parseExtra reads a JSON list of changes, and nothing after it.
func parseExtra(raw []byte) ([]incident.Change, error) {
	var changes []incident.Change
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields() // a misspelled key is an error
	if err := dec.Decode(&changes); err != nil {
		return nil, err
	}
	if changes == nil {
		return nil, errors.New("it must be a list, not null")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("there is something after the list")
	}
	return changes, nil
}

// extraRecord checks one change and turns it into a record. existing holds the
// changes there are already.
func (s *server) extraRecord(c incident.Change, existing []record) (record, error) {
	if !changeNumber.MatchString(c.ID) {
		return nil, fmt.Errorf("ID %q does not look like CHG0030001", c.ID)
	}
	if slices.ContainsFunc(existing, func(r record) bool { return r["number"] == c.ID }) {
		return nil, fmt.Errorf("%s is used already", c.ID)
	}
	service := sysID("cmdb_ci_service", c.ServiceID)
	if !slices.ContainsFunc(s.tables["cmdb_ci_service"].records, func(r record) bool { return r["sys_id"] == service }) {
		return nil, fmt.Errorf("%s: service %q does not exist", c.ID, c.ServiceID)
	}
	if !categories[string(c.Kind)] {
		return nil, fmt.Errorf("%s: kind %q is not release, config or policy", c.ID, c.Kind)
	}
	if c.Started.IsZero() || c.Finished.IsZero() {
		return nil, fmt.Errorf("%s: Started and Finished must both be set", c.ID)
	}
	if c.Finished.Before(c.Started) {
		return nil, fmt.Errorf("%s: it finished before it started", c.ID)
	}
	if c.Summary == "" {
		return nil, fmt.Errorf("%s: Summary is empty", c.ID)
	}

	started := c.Started.UTC()
	return record{
		"sys_id":            sysID("change_request", c.ID),
		"number":            c.ID,
		"cmdb_ci":           service,
		"category":          string(c.Kind),
		"start_date":        started.Format(snowTime),
		"end_date":          started.Add(extraPlanned).Format(snowTime),
		"work_start":        started.Format(snowTime),
		"work_end":          c.Finished.UTC().Format(snowTime),
		"u_git_commit":      c.Commit,
		"short_description": c.Summary,
	}, nil
}
