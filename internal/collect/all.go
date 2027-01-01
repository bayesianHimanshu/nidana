package collect

import (
	"context"
	"errors"
	"sync"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// Result is what all the collectors found together.
type Result struct {
	Evidence []incident.Evidence
	Gaps     []incident.Gap // one for each collector that could not answer
	Answered int            // how many collectors gave an answer we can use
}

// All calls every collector at the same time, and waits until each one has
// answered or run out of time. A collector that fails becomes a gap and does
// not affect the others.
//
// The evidence and the gaps follow the order of clients, whichever collector
// answers first.
//
// The error is nil or ErrUnknownService. Even then the Result is worth
// keeping, because it has the gaps.
func All(ctx context.Context, clients []*Client, req Request) (Result, error) {
	type outcome struct {
		evidence []incident.Evidence
		err      error
	}

	// Each goroutine writes only to its own element of outcomes, so they
	// cannot get in each other's way and no lock is needed. Wait returns once
	// all of them are done, and only then do we read what they wrote.
	outcomes := make([]outcome, len(clients))
	var wg sync.WaitGroup
	for i, c := range clients {
		wg.Go(func() {
			evidence, err := c.Collect(ctx, req)
			outcomes[i] = outcome{evidence, err}
		})
	}
	wg.Wait()

	var result Result
	var known, unknown int // collectors that say the service exists, or does not
	for _, o := range outcomes {
		switch {
		case o.err == nil:
			result.Answered++
			if !onlyNoPod(o.evidence) {
				known++
			}
		case errors.Is(o.err, ErrUnknownService):
			unknown++
		}
	}
	serviceUnknown := unknown > 0 && known == 0

	for i, o := range outcomes {
		switch {
		case o.err == nil:
			result.Evidence = append(result.Evidence, o.evidence...)
		case !errors.Is(o.err, ErrUnknownService):
			result.addGap(clients[i], o.err.Error())
		case !serviceUnknown:
			result.addGap(clients[i], "it does not know the service, but another collector does")
		}
	}
	if serviceUnknown {
		return result, ErrUnknownService
	}
	return result, nil
}

// onlyNoPod reports whether all that a collector found is that there is no pod. That
// looks the same for a service that does not exist, so it is no sign that one does.
func onlyNoPod(evidence []incident.Evidence) bool {
	return len(evidence) == 1 && evidence[0].Fact.Kind == incident.FactLog && evidence[0].Fact.Value == incident.LogNoPod
}

func (r *Result) addGap(c *Client, reason string) {
	r.Gaps = append(r.Gaps, incident.Gap{Collector: c.name, Reason: reason})
}
