package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// fixedNow is the clock used by tests, so results never depend on when they run.
var fixedNow = time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)

func TestEmbeddedDataLoads(t *testing.T) {
	tables, err := load(seedJSON, fixedNow)
	if err != nil {
		t.Fatalf("load(embedded data) returned error: %v", err)
	}

	wantCounts := map[string]int{
		"sys_user_group":  4,
		"cmdb_ci_service": 6,
		"cmdb_rel_ci":     8,
		"change_request":  16,
		"incident":        0, // no incidents until a fault is planted
	}
	for name, want := range wantCounts {
		if got := len(tables[name].records); got != want {
			t.Errorf("table %s has %d records, want %d", name, got, want)
		}
	}

	for name, tbl := range tables {
		ids := map[string]bool{}
		for i, r := range tbl.records {
			// Every record has exactly the table's fields.
			for _, f := range tbl.fields {
				if _, ok := r[f]; !ok {
					t.Errorf("%s record %d has no field %q", name, i, f)
				}
			}
			if len(r) != len(tbl.fields) {
				t.Errorf("%s record %d has %d fields, want %d", name, i, len(r), len(tbl.fields))
			}

			// sys_ids are unique and look like ServiceNow's.
			id := r["sys_id"]
			if len(id) != 32 || ids[id] {
				t.Errorf("%s record %d: sys_id %q is not a unique 32-character ID", name, i, id)
			}
			ids[id] = true

			// Every date is in the format that query filters rely on.
			for _, f := range tbl.dates {
				if !isSnowTime(r[f]) {
					t.Errorf("%s record %d: %s = %q is not a ServiceNow date", name, i, f, r[f])
				}
			}

			// Every reference points to a record that exists.
			for field, target := range tbl.refs {
				if !hasRecord(tables[target], r[field]) {
					t.Errorf("%s record %d: %s = %q, which is not a record in %s", name, i, field, r[field], target)
				}
			}
		}
	}
}

// hasRecord reports whether tbl has a record with the given sys_id.
func hasRecord(tbl *table, id string) bool {
	return slices.ContainsFunc(tbl.records, func(r record) bool { return r["sys_id"] == id })
}

func TestChangeTimes(t *testing.T) {
	tests := []struct {
		name   string
		change seedChange
		want   changeWindow
	}{
		{
			name:   "on time",
			change: seedChange{PlannedStartAgo: "26h", PlannedDuration: "1h", Duration: "20m"},
			want: changeWindow{
				plannedStart: fixedNow.Add(-26 * time.Hour),
				plannedEnd:   fixedNow.Add(-25 * time.Hour),
				workStart:    fixedNow.Add(-26 * time.Hour),
				workEnd:      fixedNow.Add(-26*time.Hour + 20*time.Minute),
			},
		},
		{
			name:   "started late",
			change: seedChange{PlannedStartAgo: "10h", PlannedDuration: "30m", StartedLate: "2h", Duration: "45m"},
			want: changeWindow{
				plannedStart: fixedNow.Add(-10 * time.Hour),
				plannedEnd:   fixedNow.Add(-10*time.Hour + 30*time.Minute),
				workStart:    fixedNow.Add(-8 * time.Hour),
				workEnd:      fixedNow.Add(-8*time.Hour + 45*time.Minute),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := changeTimes(tt.change, fixedNow)
			if err != nil {
				t.Fatalf("changeTimes returned error: %v", err)
			}
			if got != tt.want {
				t.Errorf("changeTimes = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestChangeTimesErrors(t *testing.T) {
	tests := []struct {
		name    string
		change  seedChange
		wantErr string
	}{
		{"bad duration", seedChange{PlannedStartAgo: "two days", PlannedDuration: "1h", Duration: "1h"}, "planned_start_ago"},
		{"days are not a unit", seedChange{PlannedStartAgo: "2d", PlannedDuration: "1h", Duration: "1h"}, "planned_start_ago"},
		{"negative", seedChange{PlannedStartAgo: "5h", PlannedDuration: "1h", StartedLate: "-1h", Duration: "1h"}, "negative"},
		{"missing", seedChange{PlannedStartAgo: "5h", PlannedDuration: "1h"}, "duration"},
		{"ends after now", seedChange{PlannedStartAgo: "1h", PlannedDuration: "30m", StartedLate: "45m", Duration: "30m"}, "after now"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := changeTimes(tt.change, fixedNow)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("changeTimes error = %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}

// TestLoadFormatsTimes checks that times come out in ServiceNow's format,
// in UTC and without fractions of a second, whatever clock is passed in.
func TestLoadFormatsTimes(t *testing.T) {
	raw := `{"teams": [{"key": "t", "name": "T", "email": "t@shop.example"}],
		"services": [{"key": "s", "criticality": 1, "team": "t"}],
		"changes": [{"service": "s", "category": "release", "planned_start_ago": "26h",
			"planned_duration": "1h", "duration": "20m", "commit": "abc", "summary": "x"}]}`

	// 13:00:00.75 in a zone five hours ahead of UTC is 08:00:00.75 UTC.
	zone := time.FixedZone("UTC+5", 5*60*60)
	now := time.Date(2026, time.December, 24, 13, 0, 0, 750_000_000, zone)

	tables, err := load([]byte(raw), now)
	if err != nil {
		t.Fatalf("load returned error: %v", err)
	}
	got := tables["change_request"].records[0]
	want := map[string]string{
		"number":     "CHG0030001",
		"start_date": "2026-12-23 06:00:00",
		"end_date":   "2026-12-23 07:00:00",
		"work_start": "2026-12-23 06:00:00",
		"work_end":   "2026-12-23 06:20:00",
	}
	for field, w := range want {
		if got[field] != w {
			t.Errorf("%s = %q, want %q", field, got[field], w)
		}
	}
}

func TestLoadRejectsBadData(t *testing.T) {
	const team = `"teams": [{"key": "t", "name": "T", "email": "t@shop.example"}]`
	const service = `"services": [{"key": "s", "criticality": 1, "team": "t"}]`

	tests := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{"not JSON", `{`, "reading seed data"},
		{"unknown JSON key", `{"teams": [{"key": "t", "nickname": "T"}]}`, `unknown field "nickname"`},
		{
			"service with unknown team",
			`{` + team + `, "services": [{"key": "s", "criticality": 1, "team": "nope"}]}`,
			`team "nope" does not exist`,
		},
		{
			"criticality out of range",
			`{` + team + `, "services": [{"key": "s", "criticality": 5, "team": "t"}]}`,
			"criticality 5",
		},
		{
			"duplicate team",
			`{"teams": [{"key": "t", "name": "A"}, {"key": "t", "name": "B"}]}`,
			`key "t" is used twice`,
		},
		{
			"dependency on unknown service",
			`{` + team + `, ` + service + `, "dependencies": [{"from": "s", "to": "nope"}]}`,
			`service "nope" does not exist`,
		},
		{
			"change to unknown service",
			`{` + team + `, ` + service + `, "changes": [{"service": "nope", "category": "release",
				"planned_start_ago": "2h", "planned_duration": "1h", "duration": "1h"}]}`,
			`CHG0030001: service "nope" does not exist`,
		},
		{
			"unknown category",
			`{` + team + `, ` + service + `, "changes": [{"service": "s", "category": "hotfix",
				"planned_start_ago": "2h", "planned_duration": "1h", "duration": "1h"}]}`,
			`category "hotfix"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := load([]byte(tt.raw), fixedNow)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("load error = %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestSysID(t *testing.T) {
	a := sysID("cmdb_ci_service", "checkout")
	if len(a) != 32 {
		t.Errorf("sysID length = %d, want 32", len(a))
	}
	if b := sysID("cmdb_ci_service", "checkout"); a != b {
		t.Errorf("sysID is not stable: %q then %q", a, b)
	}
	if c := sysID("sys_user_group", "checkout"); a == c {
		t.Errorf("sysID gave the same ID for two tables: %q", a)
	}
}
