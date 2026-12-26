package main

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"
)

// summaryEvery is how often traffic logs what happened since the last time.
const summaryEvery = time.Minute

// traffic starts visits on a fixed schedule.
type traffic struct {
	interval   time.Duration // from the start of one visit to the next
	maxWaiting int           // the most visits in progress at once
	random     *rand.Rand    // only run uses it, because it is not safe to share
	visit      func(plan) result
	log        *slog.Logger

	mu      sync.Mutex // guards summary
	summary summary
}

// run starts visits until ctx is cancelled. Then it waits for the visits in
// progress, so that no order is cut off halfway.
//
// Visits start on time even if earlier ones still wait. If each waited for the
// one before, a slow shop would get fewer visits, and look less busy than its
// customers would make it.
func (t *traffic) run(ctx context.Context) {
	var visits sync.WaitGroup
	defer t.logSummary() // the last, shorter one
	defer visits.Wait()  // runs before logSummary: the last defer runs first

	summaries := time.NewTicker(summaryEvery)
	defer summaries.Stop()

	waiting := make(chan struct{}, t.maxWaiting) // one value for each visit in progress
	start := time.Now()
	for n := 0; ; {
		// Count from the start, not from the last visit, so that small delays
		// never add up.
		next := start.Add(time.Duration(n) * t.interval)
		select {
		case <-ctx.Done():
			return
		case <-summaries.C:
			t.logSummary()
			continue
		case <-time.After(time.Until(next)):
		}
		n++

		// Choose before we know whether there is room. This way the choices are
		// the same for the same seed, however fast the shop is.
		p := newPlan(t.random)
		select {
		case waiting <- struct{}{}:
			visits.Go(func() {
				defer func() { <-waiting }()
				r := t.visit(p)
				t.count(func(s *summary) { s.add(r) })
			})
		default:
			t.count(func(s *summary) { s.skipped++ })
		}
	}
}

func (t *traffic) count(change func(*summary)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	change(&t.summary)
}

// logSummary logs what happened since the last summary, and starts a new one.
func (t *traffic) logSummary() {
	t.mu.Lock()
	s := t.summary
	t.summary = summary{}
	t.mu.Unlock()

	attrs := []any{
		"visits", s.visits, "skipped", s.skipped, "list_failed", s.listFailed,
		"placed", s.placed, "declined", s.declined, "out_of_stock", s.outOfStock, "order_failed", s.orderFailed,
		"slowest", s.slowest.Round(time.Millisecond).String(),
	}
	if s.lastFailure != "" {
		attrs = append(attrs, "last_failure", s.lastFailure)
	}
	t.log.Info("summary", attrs...)
}

// summary counts the visits that ended, and how.
type summary struct {
	visits, skipped, listFailed               int
	placed, declined, outOfStock, orderFailed int

	slowest     time.Duration // the longest visit
	lastFailure string
}

func (s *summary) add(r result) {
	s.visits++
	switch r.ended {
	case onlyListed:
	case listFailed:
		s.listFailed++
	case orderPlaced:
		s.placed++
	case orderDeclined:
		s.declined++
	case orderOutOfStock:
		s.outOfStock++
	case orderFailed:
		s.orderFailed++
	}
	s.slowest = max(s.slowest, r.took)
	if r.failure != "" {
		s.lastFailure = r.failure
	}
}
