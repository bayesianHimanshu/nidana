package score

import (
	"strings"
	"testing"

	"github.com/bayesianHimanshu/nidana/internal/ask"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

func TestSuspects(t *testing.T) {
	r := record()
	r.Harmless = []string{"CHG6", "CHG8", "CHG9"}
	label := Label{Kind: Faulty, Incident: &r, TrueChange: "E2"}
	items := []incident.Evidence{
		changeAt("E1", "CHG8", at(12, 4)), changeAt("E2", "CHG7", planted), changeAt("E3", "CHG6", at(11, 35)),
		changeAt("E4", "CHG1\x1b[2J", at(8, 0)), // not one of ours
		{ID: "E5", Fact: incident.Fact{Kind: incident.FactOwner}},
	}
	tries := []Try{
		{Call: answered(explain.LikelyCause, "E2")}, {Call: answered(explain.LikelyCause, "E2")},
		{Call: answered(explain.LikelyCause, "E1")}, {Call: answered(explain.NotClear, "E1")},
		{Call: answered(explain.NothingWrong, "")}, {Call: ask.Call{Error: "x"}},
	}
	list := suspects(label, items)
	var b strings.Builder
	writeSuspects(&b, countSuspects(list, tries), 5)
	writeUnseen(&b, "catalog", label, list)
	const want = `    suspected changes, in 5 answers:
      [E1] CHG8 config, started 12:04:00: 2, 1 of them unsure (harmless)
      [E2] CHG7 config, started 12:00:00: 2  <- the true one
      [E3] CHG6 config, started 11:35:00: 0 (harmless)
      [E4] CHG1\x1b[2J config, started 08:00:00: 0
      none: 1
    easier than it could be: it does not have the harmless change CHG9
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", &b, want)
	}
	if list[0].Answers != 0 {
		t.Error("counting changed the list of the job")
	}
	if got := suspects(Label{Kind: Healthy}, items); got != nil {
		t.Errorf("a healthy run has suspects: %+v", got)
	}
}
