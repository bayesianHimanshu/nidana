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

// first is when a number was first counted, and what shows it.
type first struct {
	since                    time.Time // of the first value that is not 0
	counterFrom, scrapesFrom string    // the names of the queries

	pods []podFirst // those that counted something
	span incident.Span
	// The pods that After and By come from. Mostly that is the same one.
	after, by *podFirst
}

// podFirst is the first event in one counter of one pod.
type podFirst struct {
	// After is zero if the pod already had events when it was first scraped. Then
	// it is replaced by the start of its process, if we can find that out.
	incident.Span
	counter, scrapes *prom.Series
	started          string // the name of the query for the start, if we asked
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
	if err := r.askMore(ctx, client, queries); err != nil {
		return err
	}

	// Some new pods already had events when they were first scraped.
	starts := map[string]query{}
	for i, n := range numbers {
		if n.first == nil {
			continue
		}
		if !n.first.find(r.answers[n.first.counterFrom], r.answers[n.first.scrapesFrom], from) {
			numbers[i].first = nil
			continue
		}
		for j := range n.first.pods {
			if p := &n.first.pods[j]; p.After.IsZero() && p.isNew(from) {
				name := p.scrapes.Labels["pod"]
				p.started = "started_" + name
				starts[p.started] = startQuery(n.countedBy, name, p.By)
			}
		}
	}
	if err := r.askMore(ctx, client, starts); err != nil {
		return err
	}
	for i, n := range numbers {
		if n.first != nil && !n.first.combine(r.answers, from) {
			numbers[i].first = nil
		}
	}
	return nil
}

// askMore asks more queries, and adds them and their answers to the others.
func (r *report) askMore(ctx context.Context, client *prom.Client, queries map[string]query) error {
	answers, err := ask(ctx, client, queries)
	if err != nil {
		return err
	}
	maps.Copy(r.queries, queries)
	maps.Copy(r.answers, answers)
	return nil
}

// startQuery asks when the process of a pod started, as it said in one scrape. The
// query is about the one second that the scrape was in, so it finds no other.
func startQuery(service, pod string, scrape time.Time) query {
	end := roundUp(scrape)
	return query{
		expr:  fmt.Sprintf(`process_start_time_seconds{job="shop",service=%q,pod=%q}`, service, pod),
		start: end.Add(-time.Second), end: end, collected: true,
	}
}

// roundUp returns t, or the next whole second.
func roundUp(t time.Time) time.Time { return t.Add(time.Second - 1).Truncate(time.Second) }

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

// find looks for the first event in each counter of each pod, and reports whether
// it can be the first of all. scrapes has the values of up for the same pods, from
// the same moments.
func (f *first) find(counters, scrapes []prom.Series, from time.Time) bool {
	for i, counter := range counters {
		pod := find(scrapes, counter.Labels["pod"])
		if pod == nil {
			return false
		}
		if span := firstIn(counter.Points, pod.Points, from); span != nil {
			f.pods = append(f.pods, podFirst{Span: *span, counter: &counters[i], scrapes: pod})
		}
	}
	if len(f.pods) == 0 {
		return false
	}
	// The earliest "by" of all. What another pod counted first came later, or at
	// least nobody saw it earlier.
	f.by = &f.pods[0]
	for i, p := range f.pods {
		if p.By.Before(f.by.By) {
			f.by = &f.pods[i]
		}
	}
	// An event that no value shows, because it only made its series appear. Long
	// before the others, it was one of its own, and "always 0" was not true.
	return !f.by.By.Before(f.since.Add(-window - scrapeInterval))
}

// combine works out the two times from those of each pod, and reports whether it
// can. answers has the starts of the processes that we asked for.
func (f *first) combine(answers map[string][]prom.Series, from time.Time) bool {
	f.after = f.by
	for i := range f.pods {
		p := &f.pods[i]
		if p.After.IsZero() {
			p.After = startedAt(answers[p.started], p.By, from)
		}
		if p.After.IsZero() {
			return false // it could have been the first, and nobody knows since when
		}
		// The earliest "after" is never later than that of f.by, so this pod could
		// have counted something before f.by did.
		if p.After.Before(f.after.After) {
			f.after = p
		}
	}
	// Whole seconds, rounded away from each other.
	f.span = incident.Span{After: f.after.After.Truncate(time.Second), By: roundUp(f.by.By)}
	return true
}

// isNew reports whether the pod appeared after we began looking. An older one can
// have counted for longer than we know.
func (p podFirst) isNew(from time.Time) bool { return p.scrapes.Points[0].Time.Sub(from) > maxAge }

// startedAt reads when a process started from what it said in one scrape. Before
// that, it cannot have counted anything. It returns the zero time if it did not say
// so, or if that cannot be right: the start must be between from and the scrape.
//
// The process works the value out from when its machine started, which Linux gives in
// whole seconds, and in hundredths of a second since then. Both are cut off and not
// rounded up. So the value can be up to 1.01 seconds too early, but not too late, and
// too early is safe here. combine cuts off the rest of the second as well.
func startedAt(started []prom.Series, scrape, from time.Time) time.Time {
	if len(started) != 1 {
		return time.Time{}
	}
	for _, p := range started[0].Points {
		// Compared as numbers first, because the value could be anything.
		if p.Time.Equal(scrape) && p.Value > float64(from.Unix()) && p.Value < float64(scrape.UnixMilli())/1000 {
			return time.UnixMilli(int64(p.Value * 1000)).UTC()
		}
	}
	return time.Time{}
}

// show adds to a fact what shows the two times.
func (f *first) show(r *report, order []string, from map[string]*prom.Series) []string {
	order = append(order, f.counterFrom, f.scrapesFrom)
	from[f.counterFrom], from[f.scrapesFrom] = f.by.counter, f.by.scrapes
	if f.after != f.by {
		// The same queries, but another pod in their answers.
		for name, s := range map[string]*prom.Series{f.counterFrom: f.after.counter, f.scrapesFrom: f.after.scrapes} {
			r.queries[name+otherPod] = r.queries[name]
			from[name+otherPod] = s
		}
		order = append(order, f.counterFrom+otherPod, f.scrapesFrom+otherPod)
	}
	if f.after.started != "" {
		order = append(order, f.after.started)
		from[f.after.started] = &r.answers[f.after.started][0]
	}
	return order
}

// otherPod is added to the name of a query if "after" comes from another pod than
// "by". Then the fact has the series of both.
const otherPod = "_other_pod"

// firstIn returns the two scrapes of one pod between which its counter first went
// up, or nil if it never did. After is zero if there was no scrape before: then the
// scrapes do not show how long the pod had been counting.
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
