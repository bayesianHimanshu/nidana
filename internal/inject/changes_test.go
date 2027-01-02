package inject

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

func TestChangeNumbers(t *testing.T) {
	before, after := harmlessChange{After: -time.Minute}, harmlessChange{After: time.Minute}
	for _, tt := range []struct {
		name     string
		harmless []harmlessChange
		release  string
		others   []string
	}{
		{"none", nil, "CHG0000008", nil},
		{"before", []harmlessChange{before}, "CHG0000009", []string{"CHG0000008"}},
		{"after", []harmlessChange{after}, "CHG0000008", []string{"CHG0000009"}},
		{"around", []harmlessChange{before, before, after}, "CHG0000010", []string{"CHG0000008", "CHG0000009", "CHG0000011"}},
	} {
		release, others := Fault{Harmless: tt.harmless}.changeNumbers(7)
		if release != tt.release || !slices.Equal(others, tt.others) {
			t.Errorf("%s: %s and %v, want %s and %v", tt.name, release, others, tt.release, tt.others)
		}
	}
}

// TestHarmlessAreInOrder: the numbers rise with time only if the list does.
func TestHarmlessAreInOrder(t *testing.T) {
	for _, f := range Faults() {
		if !slices.IsSortedFunc(f.Harmless, func(x, y harmlessChange) int { return int(x.After - y.After) }) {
			t.Errorf("%s: its harmless changes are not in the order of their times", f.Name)
		}
		for _, h := range f.Harmless {
			if h.After == 0 || h.Summary == "" {
				t.Errorf("%s: %+v is at the time of the release, or says nothing", f.Name, h)
			}
		}
	}
}

// TestPlantWithHarmless plants the release with the changes around it.
func TestPlantWithHarmless(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.plantFault(checkoutOrderID)

	var changes []incident.Change
	if err := json.Unmarshal([]byte(l.cluster().Served), &changes); err != nil || len(changes) != 3 {
		t.Fatalf("fakesnow serves %q (error %v), want three changes", l.cluster().Served, err)
	}
	release := changes[1]
	commits := map[string]bool{}
	for i, want := range []struct {
		id, summary string
		kind        incident.ChangeKind
		after       time.Duration
	}{
		{"CHG0030017", "Raise the wait for inventory answers", incident.ChangeConfig, -25 * time.Minute},
		{"CHG0030018", "Make order IDs shorter", incident.ChangeRelease, 0},
		{"CHG0030019", "Change the stock reservation settings for the sale", incident.ChangeConfig, 4 * time.Minute},
	} {
		got := changes[i]
		if got.ID != want.id || got.Summary != want.summary || got.Kind != want.kind || got.ServiceID != "checkout" {
			t.Errorf("change %d = %+v, want %+v", i, got, want)
		}
		if after := got.Started.Sub(release.Started); after != want.after {
			t.Errorf("%s is %s after the release, want %s", got.ID, after, want.after)
		}
		// Nothing else may set the release apart.
		if got.Finished.Sub(got.Started) != release.Finished.Sub(release.Started) {
			t.Errorf("%s took %s, and the release %s", got.ID, got.Finished.Sub(got.Started), release.Finished.Sub(release.Started))
		}
		if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(got.Commit) || commits[got.Commit] {
			t.Errorf("%s has the commit %q, which is not one of its own", got.ID, got.Commit)
		}
		commits[got.Commit] = true
	}

	r := l.records()[0]
	if r.ChangeID != "CHG0030018" || !r.Planted.Equal(release.Started) || !reflect.DeepEqual(r.Harmless, []string{"CHG0030017", "CHG0030019"}) {
		t.Errorf("true cause = %+v", r)
	}
	l.out.Reset()
	if err := l.in.Status(t.Context()); err != nil || !strings.Contains(l.out.String(), "CHG0030017, CHG0030018, CHG0030019: served") {
		t.Errorf("status (%v):\n%s", err, l.out)
	}

	// If it cannot finish, it names all of them, and one command removes them.
	l.change(func(c *fakeCluster) { c.Fail = "delete configmap" })
	err := l.in.Revert(t.Context())
	wantError(t, err, "CHG0030017, CHG0030018, CHG0030019 could not be confirmed as gone", "delete configmap fakesnow-changes")
	l.change(func(c *fakeCluster) { c.Fail = "" })
	l.revert()
	l.wantClean(oldImage)
}

// TestPlantInAnotherService plants a fault whose harmless change is in checkout.
func TestPlantInAnotherService(t *testing.T) {
	t.Parallel()
	l := newLabFor(t, paymentsLimit)
	l.plantFault(paymentsLimit)

	var changes []incident.Change
	if err := json.Unmarshal([]byte(l.cluster().Served), &changes); err != nil || len(changes) != 2 {
		t.Fatalf("fakesnow serves %q (error %v), want two changes", l.cluster().Served, err)
	}
	harmless, release := changes[0], changes[1]
	if harmless.ID != "CHG0030017" || harmless.ServiceID != "checkout" || harmless.Kind != incident.ChangeConfig ||
		harmless.Summary != "Shorten the wait for payment answers" || release.Started.Sub(harmless.Started) != 6*time.Minute {
		t.Errorf("harmless change = %+v", harmless)
	}
	if release.ID != "CHG0030018" || release.ServiceID != "payments" || release.Kind != incident.ChangeRelease || release.Summary != "Refuse charges over $5,000" {
		t.Errorf("release = %+v", release)
	}

	want := truth.Record{
		IncidentID: l.records()[0].IncidentID, Fault: "payments-limit", Service: "payments", Cause: truth.BadRelease,
		ChangeID: "CHG0030018", Team: "Payments", AlsoBreaks: []string{"checkout", "storefront"},
		Harmless: []string{"CHG0030017"}, HarmlessElsewhere: map[string]string{"CHG0030017": "checkout"}, Planted: release.Started,
	}
	if got := l.records()[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("true cause = %+v\nwant %+v", got, want)
	}

	// By hand, it is the image of payments, and one command for both records.
	l.change(func(c *fakeCluster) { c.Hang = "rollout status" })
	l.in.limits = limits{call: 2 * time.Second, rollout: 100 * time.Millisecond, follow: 2 * time.Second, poll: time.Millisecond}
	wantError(t, l.in.Revert(t.Context()), "could not restore payments", "set image deployment/payments payments="+oldImageOf(paymentsLimit),
		"rollout status deployment/payments", "delete configmap fakesnow-changes")
	l.change(func(c *fakeCluster) { c.Hang = "" })
	l.revert()
	l.wantClean(oldImageOf(paymentsLimit))
}
