package inject

import (
	"fmt"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// Fault is something we can break in the shop: a release of one service, built
// from the commit that runs now plus a patch.
type Fault struct {
	Name        string
	Service     string // also the name of its Deployment and container
	Description string // for whoever plants it; it never leaves this machine

	// AlsoBreaks are the other services that fail because of it, if there are any.
	AlsoBreaks []string

	Cause   truth.CauseKind
	Team    string // the team that should act, by its name in fakesnow
	Summary string // what the change record says: honest, but no more than a real one would

	// Harmless are changes that we only make up, to see if they mislead the agent.
	// They must be in the order of their times.
	Harmless []harmlessChange

	patch []byte
}

// harmlessChange is a change record for which nothing changes in the cluster.
type harmlessChange struct {
	Service string        // empty if it is the service of the fault
	After   time.Duration // from the release on; negative if it came before
	Kind    incident.ChangeKind
	Summary string
}

// serviceOf returns the service that h belongs to.
func (f Fault) serviceOf(h harmlessChange) string {
	if h.Service == "" {
		return f.Service
	}
	return h.Service
}

// Faults returns every fault we can plant.
func Faults() []Fault {
	return []Fault{checkoutDiscount, checkoutOrderID, paymentsLimit}
}

// Find returns the fault with this name.
func Find(name string) (Fault, error) {
	for _, f := range Faults() {
		if f.Name == name {
			return f, nil
		}
	}
	return Fault{}, fmt.Errorf("there is no fault called %q; see: injector list", name)
}
