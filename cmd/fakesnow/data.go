package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed" // needed for the //go:embed line below
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// seedJSON is data.json, built into the program at compile time.
//
//go:embed data.json
var seedJSON []byte

// snowTime is ServiceNow's date-time format. fakesnow always uses UTC,
// as ServiceNow does for stored values.
const snowTime = "2006-01-02 15:04:05"

// record is one row of a table, from field name to value. A reference field
// holds the sys_id of the record it points to.
type record map[string]string

// table is one ServiceNow table and its records.
type table struct {
	fields  []string          // every field the table has
	refs    map[string]string // reference fields, each mapped to the table it points to
	dates   []string          // date-time fields, stored in the snowTime format
	records []record
}

// newTables returns the five tables fakesnow serves, with no records yet.
// The field names are ServiceNow's own. Custom fields start with "u_", as
// they do in a real instance.
func newTables() map[string]*table {
	return map[string]*table{
		"sys_user_group": {
			fields: []string{"sys_id", "name", "email"},
		},
		"cmdb_ci_service": {
			// busines_criticality is spelled with one "s" on purpose: we
			// believe that is the real column name, but could not confirm it
			// in ServiceNow's public documentation.
			fields: []string{"sys_id", "name", "busines_criticality", "support_group"},
			refs:   map[string]string{"support_group": "sys_user_group"},
		},
		"cmdb_rel_ci": {
			// The parent depends on the child.
			fields: []string{"sys_id", "parent", "child", "type"},
			refs:   map[string]string{"parent": "cmdb_ci_service", "child": "cmdb_ci_service"},
		},
		"change_request": {
			// start_date and end_date are the planned times;
			// work_start and work_end are when the work really happened.
			fields: []string{
				"sys_id", "number", "cmdb_ci", "category",
				"start_date", "end_date", "work_start", "work_end",
				"u_git_commit", "short_description",
			},
			refs:  map[string]string{"cmdb_ci": "cmdb_ci_service"},
			dates: []string{"start_date", "end_date", "work_start", "work_end"},
		},
		"incident": {
			fields: []string{"sys_id", "number", "cmdb_ci", "short_description", "opened_at"},
			refs:   map[string]string{"cmdb_ci": "cmdb_ci_service"},
			dates:  []string{"opened_at"},
		},
	}
}

// seed is the shape of data.json. It uses short readable keys and times
// relative to now; load turns it into ServiceNow-style records.
type seed struct {
	Teams        []seedTeam       `json:"teams"`
	Services     []seedService    `json:"services"`
	Dependencies []seedDependency `json:"dependencies"`
	Changes      []seedChange     `json:"changes"`
}

type seedTeam struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Email string `json:"email"` // where to reach whoever is on call
}

type seedService struct {
	Key         string `json:"key"` // also the service's name
	Criticality int    `json:"criticality"`
	Team        string `json:"team"`
}

type seedDependency struct {
	From string `json:"from"` // this service needs...
	To   string `json:"to"`   // ...this one
}

// seedChange describes a change with times relative to now. Durations use
// Go's syntax, such as "26h" or "20m" (there is no unit for days).
type seedChange struct {
	Service         string `json:"service"`
	Category        string `json:"category"`
	PlannedStartAgo string `json:"planned_start_ago"`      // planned start, this long before now
	PlannedDuration string `json:"planned_duration"`       // planned length
	StartedLate     string `json:"started_late,omitempty"` // optional delay after the planned start
	Duration        string `json:"duration"`               // how long the work really took
	Commit          string `json:"commit"`
	Summary         string `json:"summary"`
}

// criticality turns a number from 1 to 4 into ServiceNow's stored value.
var criticality = map[int]string{
	1: "1 - most critical",
	2: "2 - somewhat critical",
	3: "3 - less critical",
	4: "4 - not critical",
}

// The change categories fakesnow accepts.
var categories = map[string]bool{"release": true, "config": true, "policy": true}

// load reads seed data and returns the tables, with every relative time
// turned into a real one using now. It fails if any record points to
// something that does not exist.
func load(raw []byte, now time.Time) (map[string]*table, error) {
	var s seed
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields() // a misspelled key in data.json is an error
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("reading seed data: %w", err)
	}

	// ServiceNow stores times to the second, in UTC.
	now = now.UTC().Truncate(time.Second)
	tables := newTables()

	teams, err := loadTeams(tables, s.Teams)
	if err != nil {
		return nil, err
	}
	services, err := loadServices(tables, s.Services, teams)
	if err != nil {
		return nil, err
	}
	if err := loadDependencies(tables, s.Dependencies, services); err != nil {
		return nil, err
	}
	if err := loadChanges(tables, s.Changes, services, now); err != nil {
		return nil, err
	}
	return tables, nil
}

// loadTeams adds the teams and returns a map from team key to sys_id.
func loadTeams(tables map[string]*table, teams []seedTeam) (map[string]string, error) {
	ids := map[string]string{}
	for i, t := range teams {
		if t.Key == "" {
			return nil, fmt.Errorf("teams[%d]: key is empty", i)
		}
		if _, dup := ids[t.Key]; dup {
			return nil, fmt.Errorf("teams[%d]: key %q is used twice", i, t.Key)
		}
		id := sysID("sys_user_group", t.Key)
		ids[t.Key] = id
		add(tables, "sys_user_group", record{"sys_id": id, "name": t.Name, "email": t.Email})
	}
	return ids, nil
}

// loadServices adds the services and returns a map from service key to sys_id.
func loadServices(tables map[string]*table, services []seedService, teams map[string]string) (map[string]string, error) {
	ids := map[string]string{}
	for i, s := range services {
		if s.Key == "" {
			return nil, fmt.Errorf("services[%d]: key is empty", i)
		}
		if _, dup := ids[s.Key]; dup {
			return nil, fmt.Errorf("services[%d]: key %q is used twice", i, s.Key)
		}
		team, ok := teams[s.Team]
		if !ok {
			return nil, fmt.Errorf("services[%d] %q: team %q does not exist", i, s.Key, s.Team)
		}
		crit, ok := criticality[s.Criticality]
		if !ok {
			return nil, fmt.Errorf("services[%d] %q: criticality %d is not between 1 and 4", i, s.Key, s.Criticality)
		}
		id := sysID("cmdb_ci_service", s.Key)
		ids[s.Key] = id
		add(tables, "cmdb_ci_service", record{
			"sys_id":              id,
			"name":                s.Key,
			"busines_criticality": crit,
			"support_group":       team,
		})
	}
	return ids, nil
}

// loadDependencies adds one cmdb_rel_ci record for each dependency.
func loadDependencies(tables map[string]*table, deps []seedDependency, services map[string]string) error {
	for i, d := range deps {
		from, ok := services[d.From]
		if !ok {
			return fmt.Errorf("dependencies[%d]: service %q does not exist", i, d.From)
		}
		to, ok := services[d.To]
		if !ok {
			return fmt.Errorf("dependencies[%d]: service %q does not exist", i, d.To)
		}
		add(tables, "cmdb_rel_ci", record{
			"sys_id": sysID("cmdb_rel_ci", d.From+">"+d.To),
			"parent": from,
			"child":  to,
			"type":   "Depends on::Used by",
		})
	}
	return nil
}

// loadChanges adds the changes, numbered in the order they appear.
func loadChanges(tables map[string]*table, changes []seedChange, services map[string]string, now time.Time) error {
	for i, c := range changes {
		number := fmt.Sprintf("CHG%07d", 30001+i)

		service, ok := services[c.Service]
		if !ok {
			return fmt.Errorf("changes[%d] %s: service %q does not exist", i, number, c.Service)
		}
		if !categories[c.Category] {
			return fmt.Errorf("changes[%d] %s: category %q is not release, config or policy", i, number, c.Category)
		}
		times, err := changeTimes(c, now)
		if err != nil {
			return fmt.Errorf("changes[%d] %s: %w", i, number, err)
		}

		add(tables, "change_request", record{
			"sys_id":            sysID("change_request", number),
			"number":            number,
			"cmdb_ci":           service,
			"category":          c.Category,
			"start_date":        times.plannedStart.Format(snowTime),
			"end_date":          times.plannedEnd.Format(snowTime),
			"work_start":        times.workStart.Format(snowTime),
			"work_end":          times.workEnd.Format(snowTime),
			"u_git_commit":      c.Commit,
			"short_description": c.Summary,
		})
	}
	return nil
}

// changeWindow holds the planned and actual times of one change.
type changeWindow struct {
	plannedStart, plannedEnd time.Time
	workStart, workEnd       time.Time
}

// changeTimes turns a change's relative times into real ones. Every time
// must be in the past, because these are changes that already happened.
func changeTimes(c seedChange, now time.Time) (changeWindow, error) {
	ago, err := parseOffset("planned_start_ago", c.PlannedStartAgo)
	if err != nil {
		return changeWindow{}, err
	}
	planned, err := parseOffset("planned_duration", c.PlannedDuration)
	if err != nil {
		return changeWindow{}, err
	}
	var late time.Duration // zero unless started_late is given
	if c.StartedLate != "" {
		late, err = parseOffset("started_late", c.StartedLate)
		if err != nil {
			return changeWindow{}, err
		}
	}
	took, err := parseOffset("duration", c.Duration)
	if err != nil {
		return changeWindow{}, err
	}

	var w changeWindow
	w.plannedStart = now.Add(-ago)
	w.plannedEnd = w.plannedStart.Add(planned)
	w.workStart = w.plannedStart.Add(late)
	w.workEnd = w.workStart.Add(took)

	if w.plannedEnd.After(now) || w.workEnd.After(now) {
		return changeWindow{}, errors.New("change would end after now; move it further into the past")
	}
	return w, nil
}

// parseOffset parses a duration such as "26h" and checks it is not negative.
// name is the JSON field, used in error messages.
func parseOffset(name, value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("%s: %q is negative", name, value)
	}
	return d, nil
}

// add appends a record to the named table.
func add(tables map[string]*table, name string, r record) {
	t := tables[name]
	t.records = append(t.records, r)
}

// sysID makes a 32-character hex ID like ServiceNow's from a table name and
// a readable key. The same input always gives the same ID, so IDs stay the
// same between runs and tests can rely on them.
func sysID(table, key string) string {
	sum := sha256.Sum256([]byte(table + "/" + key))
	return hex.EncodeToString(sum[:16])
}
