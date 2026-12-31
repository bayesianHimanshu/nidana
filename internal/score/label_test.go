package score

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// In these tests, a made-up fault in the catalog lasts from 12:00 to 14:00.
var planted = time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)

func at(hour, minute int) time.Time {
	return time.Date(2026, time.December, 24, hour, minute, 0, 0, time.UTC)
}

func record() truth.Record {
	return truth.Record{
		IncidentID: "inc-1", Fault: "made-up", Service: "catalog", Cause: truth.BadRelease,
		ChangeID: "CHG7", Team: "Catalog", Planted: planted, Reverted: at(14, 0),
	}
}

// runAt is a run about the catalog that was made at the end of its window.
func runAt(since, until time.Time) evidence.Run {
	return evidence.Run{Service: "catalog", Since: since, Until: until, Started: until, Finished: until.Add(time.Second),
		Collectors: []string{"changes", "owners"}}
}

func changeAt(id, number string, started time.Time) incident.Evidence {
	return incident.Evidence{ID: id, Fact: incident.Fact{Kind: incident.FactChange, ServiceID: "catalog", Subject: number, Value: "config", Time: started}}
}

func TestLabelRun(t *testing.T) {
	still := record()
	still.Reverted = time.Time{}
	later := record() // the same change number again, for a fault from 20:00 on
	later.IncidentID, later.Planted, later.Reverted = "inc-2", at(20, 0), time.Time{}

	// E1 has the right number, but is from another time. E2 is the true change.
	items := []incident.Evidence{changeAt("E1", "CHG7", at(9, 0)), changeAt("E2", "CHG7", planted), changeAt("E3", "CHG6", planted)}

	incomplete := runAt(at(8, 0), at(11, 0))
	incomplete.Gaps = []incident.Gap{{Collector: "owners"}}
	interrupted := runAt(at(8, 0), at(11, 0))
	interrupted.Interrupted = true
	gapDuring := runAt(at(8, 0), at(13, 0))
	gapDuring.Gaps = incomplete.Gaps
	other := runAt(at(8, 0), at(13, 0))
	other.Service = "payments"
	otherAfter := runAt(at(13, 0), at(15, 0))
	otherAfter.Service = "payments"
	tooLate := runAt(at(8, 0), at(13, 0))
	tooLate.Finished = at(14, 30)
	future := runAt(at(8, 0), at(13, 0))
	future.Finished = at(11, 0)

	tests := []struct {
		name    string
		run     evidence.Run
		items   []incident.Evidence
		records []truth.Record
		want    Kind   // empty if it is refused
		wantErr string // a piece of the reason
	}{
		{"during the fault", runAt(at(8, 0), at(13, 0)), items, []truth.Record{record()}, Faulty, ""},
		{"during a fault that is still there", runAt(at(8, 0), at(13, 0)), items, []truth.Record{still}, Faulty, ""},
		{"exactly 5 minutes after the start", runAt(at(8, 0), at(12, 5)), items, []truth.Record{record()}, Faulty, ""},
		{"the window starts during the fault", runAt(at(12, 30), at(13, 0)), items, []truth.Record{record()}, Faulty, ""},
		{"during the fault, with a gap", gapDuring, items, []truth.Record{record()}, Faulty, ""},

		{"before the fault", runAt(at(8, 0), at(11, 59)), items, []truth.Record{record()}, Healthy, ""},
		{"after the fault", runAt(at(14, 1), at(15, 0)), items, []truth.Record{record()}, Healthy, ""},
		{"between two faults", runAt(at(15, 0), at(19, 0)), items, []truth.Record{record(), later}, Healthy, ""},
		{"no faults at all", runAt(at(8, 0), at(13, 0)), items, nil, Healthy, ""},

		{"just planted", runAt(at(8, 0), planted), items, []truth.Record{record()}, "", "too soon after"},
		{"a second too soon", runAt(at(8, 0), at(12, 5).Add(-time.Second)), items, []truth.Record{record()}, "", "too soon after the fault was planted: 4m59s"},
		{"the fault is over", runAt(at(8, 0), at(15, 0)), items, []truth.Record{record()}, "", "already over (inc-1)"},
		{"the fault is just over", runAt(at(8, 0), at(14, 0)), items, []truth.Record{record()}, "", "already over"},
		{"the window touches the end of the fault", runAt(at(14, 0), at(15, 0)), items, []truth.Record{record()}, "", "already over"},
		{"one fault is over, another is there", runAt(at(8, 0), at(21, 0)), items, []truth.Record{later, record()}, "", "already over (inc-1)"},
		{"another service", other, items, []truth.Record{record()}, "", "about payments, but the fault was in catalog"},
		{"another service, after the fault", otherAfter, items, []truth.Record{record()}, "", "already over"},
		{"made after the revert", tooLate, items, []truth.Record{record()}, "", "after the fault was reverted"},
		{"a window in the future", future, items, []truth.Record{record()}, "", "ends after the run was made"},
		{"the true change is missing", runAt(at(8, 0), at(13, 0)), items[2:], []truth.Record{record()}, "", "not in its evidence"},
		{"only the number is the same", runAt(at(8, 0), at(13, 0)), items[:1], []truth.Record{record()}, "", "not in its evidence"},
		{"healthy, with a gap", incomplete, items, []truth.Record{record()}, "", "incomplete"},
		{"healthy, but interrupted", interrupted, items, nil, "", "incomplete"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := LabelRun(tt.run, tt.items, tt.records)
			if tt.want == "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("label = %+v, err = %v; want %q", got, err, tt.wantErr)
				}
				return
			}
			if err != nil || got.Kind != tt.want {
				t.Fatalf("label = %+v, err = %v; want %s", got, err, tt.want)
			}
			if tt.want == Faulty && (got.TrueChange != "E2" || got.Incident.IncidentID != "inc-1") || tt.want == Healthy && got != (Label{Kind: Healthy}) {
				t.Errorf("label = %+v, want E2 of inc-1 for a faulty run only", got)
			}
		})
	}
}

func TestLoadTruth(t *testing.T) {
	dir := t.TempDir()
	active := func(content string) {
		if err := os.WriteFile(filepath.Join(dir, truth.ActiveFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := truth.Save(dir, record()); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadTruth(dir); err != nil || len(got) != 1 {
		t.Errorf("records = %v (%v), want one", got, err)
	}
	active(`{"truth":{"incident_id":"inc-1"},"old_image":"x"}`)
	if got, err := LoadTruth(dir); err != nil || len(got) != 1 {
		t.Errorf("planted now: records = %v (%v), want one", got, err)
	}
	for _, content := range []string{`{"truth":{"incident_id":"inc-9"}}`, `{}`} {
		active(content)
		if _, err := LoadTruth(dir); err == nil || !strings.Contains(err.Error(), "injector revert") {
			t.Errorf("half planted (%s): err = %v, want that a revert is needed", content, err)
		}
	}
	active("{")
	if _, err := LoadTruth(dir); err == nil {
		t.Error("no error for a broken active.json")
	}
	if _, err := LoadTruth(filepath.Join(dir, "typo")); err == nil || !strings.Contains(err.Error(), "every run would look healthy") {
		t.Errorf("err = %v, want that there is no such folder", err)
	}
}
