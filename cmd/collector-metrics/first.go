package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/prom"
)

// This file works out when something was counted for the first time, if there was
// none of it before. The counters themselves say that to within one scrape, about
// 15 seconds. A rate cannot: each of its values is about 5 minutes, and it misses
// the first event of a series that only appears with that event.

// first is when a number was first counted, and the two series that show it.
type first struct {
	span                     incident.Span
	counter, scrapes         *prom.Series
	counterFrom, scrapesFrom string    // the names of their queries
	since                    time.Time // of the first value that is not 0
}

// findFirst finds the first event for the numbers that were always 0 before. It
// asks Prometheus only about those, so most of the time it asks nothing.
func (r *report) findFirst(ctx context.Context, client *prom.Client, numbers []number) error {
	// The same time as the values for every minute, whose first one is about the 5
	// minutes before it.
	from := r.queries[qRequests+byMinute].start.Add(-window)
	collected := func(expr string) query { return query{expr: expr, start: from, end: r.until, collected: true} }

	queries := map[string]query{}
	for i, n := range numbers {
		if !incident.HasOnset(n.name) || r.silence(n.countedBy) != incident.NotMissing {
			continue
		}
		points, err := r.history(n)
		if err != nil {
			return err
		}
		since := fromZero(points, r.until)
		if since.IsZero() {
			continue
		}
		numbers[i].first = &first{since: since, counterFrom: fmt.Sprintf("counter_%d", i+1), scrapesFrom: "scrapes_" + n.countedBy}
		queries[numbers[i].first.counterFrom] = collected(n.counter(r.service))
		queries[numbers[i].first.scrapesFrom] = collected(fmt.Sprintf(`up{job="shop",service=%q}`, n.countedBy))
	}
	if len(queries) == 0 {
		return nil
	}
	answers, err := ask(ctx, client, queries)
	if err != nil {
		return err
	}
	maps.Copy(r.queries, queries)
	maps.Copy(r.answers, answers)
	for i := range numbers {
		if f := numbers[i].first; f != nil && !f.find(answers[f.counterFrom], answers[f.scrapesFrom], from) {
			numbers[i].first = nil
		}
	}
	return nil
}

// fromZero returns the time of the first value that is not 0. It returns the zero
// time if there are too few zeros before it to call that usual, or if there was
// another 0 since.
func fromZero(points []prom.Point, until time.Time) time.Time {
	i := slices.IndexFunc(points, func(p prom.Point) bool { return p.Value != 0 })
	if i < 1 || countUsual(points[:i], until) < incident.MinEarlier || lowest(points[i:]) == 0 {
		return time.Time{}
	}
	return points[i].Time
}

// counter returns the counter behind n, as Prometheus names it. %q writes a label
// the way Prometheus reads it.
func (n number) counter(service string) string {
	switch n.name {
	case incident.MetricRequests:
		return fmt.Sprintf(`shop_http_requests_total{job="shop",service=%q,method=%q,route=%q}`, service, n.of.Method, n.of.Route)
	case incident.MetricErrorShare:
		return fmt.Sprintf(`shop_http_requests_total{job="shop",service=%q,method=%q,route=%q,status=~"5.."}`, service, n.of.Method, n.of.Route)
	case incident.MetricFailedCalls:
		return fmt.Sprintf(`shop_calls_total{job="shop",service=%q,target=%q,outcome=%q}`, service, n.of.Target, n.of.Outcome)
	case incident.MetricCallsReceived:
		return fmt.Sprintf(`shop_calls_total{job="shop",service=%q,target=%q,outcome=%q}`, n.of.Caller, service, n.of.Outcome)
	}
	return fmt.Sprintf(`shop_db_transactions_total{job="shop",service=%q,outcome=%q}`, service, n.of.Outcome)
}

// find looks for the first event in the counters of all pods, and reports whether
// it can say when that was counted. scrapes has the values of up for the same
// pods, from the same moments.
func (f *first) find(counters, scrapes []prom.Series, from time.Time) bool {
	for i, counter := range counters {
		pod := find(scrapes, counter.Labels["pod"])
		if pod == nil {
			return false
		}
		span := firstIn(counter.Points, pod.Points, from)
		if span != nil && (f.counter == nil || span.By.Before(f.span.By)) {
			f.span, f.counter, f.scrapes = *span, &counters[i], pod
		}
	}
	if f.counter == nil || f.span.After.IsZero() {
		return false
	}
	// An event that no value shows, because it only made its series appear. Long
	// before the others, it was one of its own, and "always 0" was not true.
	if f.span.By.Before(f.since.Add(-window - scrapeInterval)) {
		return false
	}
	// Whole seconds, rounded away from each other.
	f.span.After = f.span.After.Truncate(time.Second)
	f.span.By = f.span.By.Add(time.Second - 1).Truncate(time.Second)
	return true
}

// firstIn returns the two scrapes of one pod between which its counter first went
// up, or nil if it never did. After is zero if there was no scrape before: then
// nobody knows how long the pod had been counting.
func firstIn(counter, scrapes []prom.Point, from time.Time) *incident.Span {
	counted := map[time.Time]float64{}
	for _, p := range counter {
		counted[p.Time] = p.Value
	}
	var last time.Time
	before := 0.0
	for _, p := range scrapes {
		if p.Value != 1 {
			continue // the pod did not answer, so this says nothing about its counters
		}
		// 0 if there is no such series yet: it can appear with the first event.
		now := counted[p.Time]
		// A pod that was there before we looked has counted for longer.
		old := last.IsZero() && p.Time.Sub(from) <= maxAge
		// A counter that went down has started again from 0, so what it has now is
		// new as well.
		if !old && now != before && now > 0 {
			return &incident.Span{After: last, By: p.Time}
		}
		before, last = now, p.Time
	}
	return nil
}
