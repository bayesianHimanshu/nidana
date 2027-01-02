package inject

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// changeNumbers returns the numbers for the release and for the harmless changes,
// if highest is the highest one so far. Numbers rise with time, so they do not show
// which change is the real one.
func (f Fault) changeNumbers(highest int) (release string, harmless []string) {
	next := highest + 1
	take := func() string {
		next++
		return fmt.Sprintf("CHG%07d", next-1)
	}
	for _, h := range f.Harmless {
		if release == "" && h.After > 0 {
			release = take()
		}
		harmless = append(harmless, take())
	}
	if release == "" {
		release = take()
	}
	return release, harmless
}

// changes returns the records of the release and of the harmless changes, oldest
// first. Apart from the kind, they must look alike. So all of them have a commit, as
// every change in fakesnow does, and took equally long.
func (f Fault) changes(a *active, started, finished time.Time) []incident.Change {
	list := []incident.Change{{
		ID: a.Truth.ChangeID, ServiceID: f.Service, Kind: incident.ChangeRelease,
		Started: started, Finished: finished, Commit: a.Commit, Summary: f.Summary,
	}}
	for i, h := range f.Harmless {
		commit := sha1.Sum([]byte(a.Commit + "\n" + h.Summary)) // made up, like that of the release
		list = append(list, incident.Change{
			ID: a.Truth.Harmless[i], ServiceID: f.serviceOf(h), Kind: h.Kind,
			Started: started.Add(h.After), Finished: finished.Add(h.After), Commit: hex.EncodeToString(commit[:]), Summary: h.Summary,
		})
	}
	slices.SortFunc(list, func(x, y incident.Change) int { return x.Started.Compare(y.Started) })
	return list
}

// harmlessElsewhere returns the services of the harmless changes that do not belong to
// the service of the fault, by the numbers of the changes. Without any, it is nil.
func (f Fault) harmlessElsewhere(numbers []string) map[string]string {
	var elsewhere map[string]string
	for i, h := range f.Harmless {
		if service := f.serviceOf(h); service != f.Service {
			if elsewhere == nil {
				elsewhere = map[string]string{}
			}
			elsewhere[numbers[i]] = service
		}
	}
	return elsewhere
}

// changeNames names every change that was published, such as "CHG0030017".
func (a *active) changeNames() string {
	all := append([]string{a.Truth.ChangeID}, a.Truth.Harmless...)
	slices.Sort(all)
	return strings.Join(all, ", ")
}
