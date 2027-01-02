package score

import (
	"strings"
	"testing"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// wideRecord is a fault in the catalog that breaks the storefront too.
func wideRecord() truth.Record {
	r := record()
	r.AlsoBreaks = []string{"storefront"}
	r.Harmless, r.HarmlessElsewhere = []string{"CHG6"}, map[string]string{"CHG6": "storefront"}
	return r
}

func about(service string, r evidence.Run) evidence.Run {
	r.Service = service
	return r
}

func TestLabelElsewhere(t *testing.T) {
	during := runAt(at(8, 0), at(13, 0))
	harmless, true7 := changeAt("E1", "CHG6", at(11, 54)), changeAt("E2", "CHG7", planted)
	tests := []struct {
		name       string
		run        evidence.Run
		items      []incident.Evidence
		trueChange string
		elsewhere  bool
		wantErr    string // empty if it can be scored
	}{
		{"without the true change", about("storefront", during), []incident.Evidence{harmless}, "", true, ""},
		{"with the true change", about("storefront", during), []incident.Evidence{harmless, true7}, "E2", true, ""},
		{"the service itself", during, []incident.Evidence{true7}, "E2", false, ""},
		{"the service itself, without the true change", during, []incident.Evidence{harmless}, "", false, "not in its evidence"},
		{"a service that it does not break", about("payments", during), nil, "", false, "about payments, but the fault was in catalog"},
		{"too soon", about("storefront", runAt(at(8, 0), at(12, 4))), nil, "", false, "too soon after"},
		{"over", about("storefront", runAt(at(8, 0), at(15, 0))), nil, "", false, "already over"},
	}
	for _, tt := range tests {
		got, err := LabelRun(tt.run, tt.items, []truth.Record{wideRecord()})
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%s: label = %+v, err = %v; want %q", tt.name, got, err, tt.wantErr)
			}
			continue
		}
		if err != nil || got.Kind != Faulty || got.TrueChange != tt.trueChange || got.Elsewhere != tt.elsewhere {
			t.Errorf("%s: label = %+v (%v), want %q and %t", tt.name, got, err, tt.trueChange, tt.elsewhere)
		}
	}
}

// TestNoTrueChange: evidence without an ID must not become the true change.
func TestNoTrueChange(t *testing.T) {
	r := wideRecord()
	for _, s := range suspects(Label{Kind: Faulty, Incident: &r, Elsewhere: true}, []incident.Evidence{changeAt("", "CHG6", planted)}) {
		if s.True {
			t.Errorf("%+v is marked as the true change", s)
		}
	}
}

func TestReportElsewhere(t *testing.T) {
	r := wideRecord()
	jobs := twoJobs(t)[:1]
	jobs[0].Folder, jobs[0].Run.Service = "runs/a", "storefront"
	jobs[0].Label = Label{Kind: Faulty, Incident: &r, Elsewhere: true}
	jobs[0].Changes = suspects(jobs[0].Label, []incident.Evidence{changeAt("E1", "CHG6", at(11, 54))})
	tries := []Try{
		try(0, 1, explain.LikelyCause, "", explain.Medium, 1),
		try(0, 2, explain.LikelyCause, "E1", explain.High, 1),
		try(0, 3, explain.NotClear, "", explain.Low, 1),
	}
	tries[0].Call.Checked.Answer.Summary = "The catalog\x1b[2J\nforged"
	for i := range tries {
		tries[i].Verdict = Judge(jobs[0].Label, tries[i].Call)
	}

	const label = `faulty: storefront, but the cause is in catalog; the true change CHG7 is not in the evidence, so "right" is not possible (inc-1)`
	var b strings.Builder
	if err := WriteLabels(&b, jobs, nil); err != nil || b.String() != "runs/a\n  "+label+"\n" {
		t.Errorf("labels (%v):\n%s", err, &b)
	}

	b.Reset()
	if err := (Report{Runs: NewResults(jobs, tries)}).Write(&b); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\nFAULTY runs with the cause in another service: 1\n  runs/a\n    " + label + "\n" +
			"    right: not possible, in 3 answers\n    no change named: 1, wrong: 1, unsure: 1, calls that failed: 0\n",
		"      [E1] CHG6 config, started 11:54:00: 1 (harmless)\n      none: 2\n",
		"Wrong answers and false alarms: 1, of which 1 with high confidence\n",
		"\nNo change named: 1. Judge these yourself: do they blame the right service?\n" +
			"  medium confidence: runs/a, try 1, the cause is in catalog\n    \"The catalog\\x1b[2J\\nforged\"\n",
		"For each right answer: there is none\n  This includes 3 calls about runs for which no answer can be right.\n",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the report does not contain\n%s\nit is:\n%s", want, &b)
		}
	}
	for _, not := range []string{"95% range", "FAULTY runs:", "<- the true one", "easier than"} {
		if strings.Contains(b.String(), not) {
			t.Errorf("the report contains %q:\n%s", not, &b)
		}
	}

	// A run about the service itself can never have the harmless change of another one.
	b.Reset()
	writeUnseen(&b, "catalog", Label{Kind: Faulty, Incident: &r, TrueChange: "E2"}, nil)
	if b.Len() > 0 {
		t.Errorf("it says %q", &b)
	}
	writeUnseen(&b, "storefront", jobs[0].Label, nil)
	if !strings.Contains(b.String(), "CHG6") {
		t.Errorf("it does not name the change that is missing: %q", &b)
	}
}
