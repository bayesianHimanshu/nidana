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

	Cause   truth.CauseKind
	Team    string // the team that should act, by its name in fakesnow
	Summary string // what the change record says: honest, but no more than a real one would

	// Harmless are changes of the same service that we only make up, to see if they
	// mislead the agent. They must be in the order of their times.
	Harmless []harmlessChange

	patch []byte
}

// harmlessChange is a change record for which nothing changes in the cluster.
type harmlessChange struct {
	After   time.Duration // from the release on; negative if it came before
	Kind    incident.ChangeKind
	Summary string
}

// Faults returns every fault we can plant.
func Faults() []Fault {
	return []Fault{checkoutDiscount, checkoutOrderID}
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
