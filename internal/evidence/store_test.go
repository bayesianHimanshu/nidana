package evidence

import (
	"testing"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// item returns evidence that can be recognised by its subject.
func item(subject string) incident.Evidence {
	return incident.Evidence{
		Collector: "changes",
		Query:     "work_start<=x",
		Fact:      incident.Fact{Kind: incident.FactChange, ServiceID: "checkout", Subject: subject},
		Raw:       []byte(`{"number": "` + subject + `"}`),
	}
}

func TestStore(t *testing.T) {
	var s Store
	if _, ok := s.Get("E1"); ok {
		t.Error("an empty store has E1")
	}

	second := item("CHG2")
	second.ID = "E1" // must be ignored
	if a, b := s.Add(item("CHG1")), s.Add(second); a != "E1" || b != "E2" {
		t.Errorf("IDs = %s, %s; want E1, E2", a, b)
	}

	if e, ok := s.Get("E2"); !ok || e.ID != "E2" || e.Fact.Subject != "CHG2" {
		t.Errorf("Get(E2) = %+v, %v; want CHG2 with ID E2", e, ok)
	}
	for _, id := range []string{"", "E0", "E3", "e1"} {
		if _, ok := s.Get(id); ok {
			t.Errorf("Get(%q) found something, want nothing", id)
		}
	}

	all := s.All()
	if len(all) != 2 || all[0].ID != "E1" || all[1].ID != "E2" {
		t.Fatalf("All = %+v, want E1 and E2", all)
	}
	all[0].ID = "changed"
	if e, _ := s.Get("E1"); e.ID != "E1" {
		t.Error("changing the result of All changed the store")
	}
}
