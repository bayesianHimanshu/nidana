package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/prom"
)

// The time budget. internal/collect waits 10 seconds for us, and internal/serve
// cuts off an answer after 10 seconds. So we stop at 8, and our own error still
// arrives, which says more than "it did not answer".
const (
	totalTimeout = 8 * time.Second // for all queries together, also those that are only asked later
	atOnce       = 4               // how many run at the same time, so that we do not crowd Prometheus
)

// window is how long "now" is, and also the step from one value to the next.
const window = incident.MetricWindow

// maxHistory is how far back we look for what is usual, "now" included.
const maxHistory = 24 * time.Hour

// The names of the queries. They are also the keys in Raw, if a fact needs more
// than one of them.
const (
	qUp           = "up"
	qScraped      = "scraped"
	qLastSeen     = "last_seen"
	qLastAnswered = "last_answered"
	qCoverage     = "coverage"

	qRequests     = "requests"
	qErrorShare   = "error_share"
	qDuration     = "p95"
	qEdges        = "edges"
	qFailedCalls  = "failed_calls"
	qReceived     = "calls_received"
	qTransactions = "failed_transactions"
	qConnections  = "connections"
	qLimit        = "connections_limit"
)

// byMinute is added to the name of a query that asks for the same 5-minute
// values, but for one every minute. See onset.go.
const byMinute = "_by_minute"

// query is one question for Prometheus, with the time it is about.
type query struct {
	expr       string
	start, end time.Time     // the same for a question about one moment
	step       time.Duration // from one value to the next; 0 for a question about one moment
	collected  bool          // every value as it was collected, not one for each step
}

func (q query) String() string {
	if q.collected {
		return fmt.Sprintf("%s from %s to %s as collected", q.expr, q.start.Format(time.RFC3339), q.end.Format(time.RFC3339))
	}
	if q.step == 0 {
		return fmt.Sprintf("%s at %s", q.expr, q.end.Format(time.RFC3339))
	}
	return fmt.Sprintf("%s from %s to %s every %s", q.expr, q.start.Format(time.RFC3339), q.end.Format(time.RFC3339), q.step)
}

// newQueries returns every query for one request. All their times come from the
// request, never from the clock.
//
// A range ends exactly at req.Until, so its last value is about the last 5
// minutes: that is "now". The values before it are the earlier ones. The first
// one still starts after req.Since.
func newQueries(req collector.Request) map[string]query {
	until := req.Until.UTC()
	steps := int(min(until.Sub(req.Since), maxHistory) / window)
	start := until.Add(-time.Duration(max(steps-1, 0)) * window)
	// The first of these values starts after req.Since too.
	minutes := int(min(until.Sub(req.Since)-window, lookBack) / time.Minute)
	look := until.Add(-time.Duration(max(minutes, 0)) * time.Minute)

	// The name has been checked, so it has no quotes or backslashes.
	fill := strings.NewReplacer(
		"$SERVICE", req.Service,
		"$REQUESTS", `shop_http_requests_total{job="shop",service="`+req.Service+`",route!~"/healthz|/readyz|/metrics"`,
	).Replace
	moment := func(expr string) query { return query{expr: fill(expr), start: until, end: until} }
	history := func(expr string) query { return query{expr: fill(expr), start: start, end: until, step: window} }

	queries := map[string]query{
		// For all services: we also need to know whether those that call this
		// one answer, and whether Prometheus has any data at all.
		qUp: moment(`up{job="shop"}`),
		// When each of those values was collected. Prometheus also returns values
		// that are up to 5 minutes old.
		qScraped: moment(`timestamp(up{job="shop"})`),
		// Checked once a minute; see incident.State for what that means.
		qLastSeen:     moment(`max by (pod) (max_over_time(timestamp(up{job="shop",service="$SERVICE"})[7d:1m]))`),
		qLastAnswered: moment(`max by (pod) (max_over_time(timestamp(up{job="shop",service="$SERVICE"} == 1)[7d:1m]))`),
		// How often Prometheus collected in each 5 minutes, for the pod with the most.
		qCoverage: history(`max(count_over_time(up{job="shop"}[5m]))`),

		qRequests: history(`sum by (method, route) (rate($REQUESTS}[5m]))`),
		// The part after "or" is 0 for a route without 5xx answers. Without
		// requests, this is 0/0, which is NaN.
		qErrorShare: history(`(sum by (method, route) (rate($REQUESTS,status=~"5.."}[5m]))` +
			` or 0 * sum by (method, route) (rate($REQUESTS}[5m])))` +
			` / sum by (method, route) (rate($REQUESTS}[5m]))`),
		qDuration: history(`histogram_quantile(0.95, sum by (method, route, le) (rate(` +
			`shop_http_request_duration_seconds_bucket{job="shop",service="$SERVICE",route!~"/healthz|/readyz|/metrics"}[5m])))`),
		// Of all services, at any time: the shop has one list of edges, and right
		// now all of it may be silent.
		qEdges: history(`group by (le) (shop_http_request_duration_seconds_bucket{job="shop"})`),

		qFailedCalls: history(`sum by (target, outcome) (rate(shop_calls_total{job="shop",service="$SERVICE",outcome!="success"}[5m]))`),
		// Counted by the callers, so it works even if this service is silent.
		qReceived: history(`sum by (service, outcome) (rate(shop_calls_total{job="shop",target="$SERVICE"}[5m]))`),

		// "refused" means the database worked and the answer was no, such as "out
		// of stock".
		qTransactions: history(`sum by (outcome) (rate(shop_db_transactions_total{job="shop",service="$SERVICE",outcome!~"success|refused"}[5m]))`),
		qConnections:  history(`max(max_over_time(shop_db_connections_in_use{job="shop",service="$SERVICE"}[5m]))`),
		qLimit:        history(`max(max_over_time(shop_db_connections_limit{job="shop",service="$SERVICE"}[5m]))`),
	}
	for _, name := range []string{qCoverage, qRequests, qErrorShare, qFailedCalls, qReceived, qTransactions} {
		q := queries[name]
		q.start, q.step = look, time.Minute
		queries[name+byMinute] = q
	}
	return queries
}

// ask runs all queries, a few at a time. If one fails, it stops the others and
// returns that error: half of the answers could look like a whole answer.
func ask(ctx context.Context, client *prom.Client, queries map[string]query) (map[string][]prom.Series, error) {
	// The first error given to stop is kept as the cause. Later ones, such as
	// from the queries that it stops, are ignored.
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)

	answers := make(map[string][]prom.Series, len(queries))
	var mu sync.Mutex                      // guards answers
	running := make(chan struct{}, atOnce) // one value for each query in progress
	var wg sync.WaitGroup
	for name, q := range queries {
		wg.Go(func() {
			select {
			case running <- struct{}{}:
				defer func() { <-running }()
			case <-ctx.Done():
				return
			}
			var series []prom.Series
			var err error
			switch {
			case q.collected:
				series, err = client.Samples(ctx, q.expr, q.start, q.end)
			case q.step > 0:
				series, err = client.QueryRange(ctx, q.expr, q.start, q.end, q.step)
			default:
				series, err = client.Query(ctx, q.expr, q.end)
			}
			if err != nil {
				stop(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			answers[name] = series
		})
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	return answers, nil
}
