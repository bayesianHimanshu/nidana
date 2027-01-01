package main

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/prom"
)

// numbers lists the numbers Prometheus has about the service, one for each fact.
// Numbers it never had since req.Since are left out, such as those of a database
// for a service that has none.
func (r *report) numbers() ([]number, error) {
	edges, err := bucketEdges(r.answers[qEdges])
	if err != nil {
		return nil, err
	}
	if len(edges) == 0 && len(r.answers[qDuration]) > 0 {
		return nil, errors.New("there are durations of requests in Prometheus, but no edges of buckets")
	}

	// For each route: requests, share of 5xx, duration.
	var routes []number
	for order, kind := range []struct{ query, name string }{
		{qRequests, incident.MetricRequests},
		{qErrorShare, incident.MetricErrorShare},
		{qDuration, incident.MetricDuration},
	} {
		for i, s := range r.answers[kind.query] {
			n := number{
				name: kind.name, of: incident.Of{Method: s.Labels["method"], Route: s.Labels["route"]},
				from: kind.query, series: &r.answers[kind.query][i], countedBy: r.service, toRange: incident.Exactly, order: order,
			}
			if kind.name == incident.MetricDuration {
				n.toRange = edges.around
				if n.requests = sameRoute(r.answers[qRequests], s); n.requests == nil {
					return nil, fmt.Errorf("there are durations for %s %s, but no number of requests", n.of.Method, n.of.Route)
				}
			}
			routes = append(routes, n)
		}
	}
	slices.SortStableFunc(routes, func(a, b number) int {
		return cmp.Or(cmp.Compare(a.of.Route, b.of.Route), cmp.Compare(a.of.Method, b.of.Method), cmp.Compare(a.order, b.order))
	})

	outcomes := func(name, query string, of func(prom.Series) incident.Of, countedBy func(prom.Series) string) []number {
		var out []number
		for i, s := range r.answers[query] {
			out = append(out, number{
				name: name, of: of(s), from: query, series: &r.answers[query][i], countedBy: countedBy(s), toRange: incident.Exactly,
			})
		}
		// Those that are always 0 go last, so that the ones with news are easy to find.
		slices.SortFunc(out, func(a, b number) int {
			return cmp.Or(cmp.Compare(a.of.Target, b.of.Target), cmp.Compare(a.of.Caller, b.of.Caller),
				compareBool(a.alwaysZero(), b.alwaysZero()), cmp.Compare(a.of.Outcome, b.of.Outcome))
		})
		return out
	}
	itself := func(prom.Series) string { return r.service }

	numbers := slices.Concat(
		routes,
		outcomes(incident.MetricFailedCalls, qFailedCalls, func(s prom.Series) incident.Of {
			return incident.Of{Target: s.Labels["target"], Outcome: s.Labels["outcome"]}
		}, itself),
		// The callers count these, so what matters is whether they answer.
		outcomes(incident.MetricCallsReceived, qReceived, func(s prom.Series) incident.Of {
			return incident.Of{Caller: s.Labels["service"], Outcome: s.Labels["outcome"]}
		}, func(s prom.Series) string { return s.Labels["service"] }),
		outcomes(incident.MetricFailedTransactions, qTransactions, func(s prom.Series) incident.Of {
			return incident.Of{Outcome: s.Labels["outcome"]}
		}, itself),
	)
	for i := range r.answers[qConnections] { // at most one
		if len(r.answers[qLimit]) == 0 {
			return nil, errors.New("there are connections in use, but not their limit")
		}
		numbers = append(numbers, number{
			name: incident.MetricConnections, from: qConnections, series: &r.answers[qConnections][i],
			countedBy: r.service, toRange: incident.Exactly, limit: &r.answers[qLimit][0],
		})
	}

	return numbers, nil
}

// number is one series, and what we need to know to make a fact of it.
type number struct {
	name      string // one of the Metric constants
	of        incident.Of
	from      string // the name of the query
	series    *prom.Series
	countedBy string // the service that counts it: if that is silent, there is no number
	toRange   func(float64) incident.Range
	order     int // among the numbers of one route

	requests *prom.Series // for a percentile: requests per second, for the same route
	limit    *prom.Series // for connections
	first    *first       // when it was first counted, if that is known
}

func (n number) alwaysZero() bool {
	return !slices.ContainsFunc(n.series.Points, func(p prom.Point) bool { return p.Value != 0 })
}

// values returns the values of s, which is a series of n. It is an error if one of
// them cannot be right.
func (n number) values(s *prom.Series) ([]prom.Point, error) {
	points := slices.Clone(s.Points)
	for i, p := range points {
		if math.IsInf(p.Value, 0) || (math.IsNaN(p.Value) && n.name != incident.MetricErrorShare && n.name != incident.MetricDuration) {
			return nil, fmt.Errorf("got %v from Prometheus for %s", p.Value, n.name)
		}
		// Dividing two sums that should be equal can give a tiny bit more than 1.
		if n.name == incident.MetricErrorShare && math.Abs(p.Value-1) < almost {
			points[i].Value = 1
		}
	}
	return points, nil
}

func (r *report) addNumber(n number) error {
	m := &incident.Metric{Of: n.of, Unit: incident.UnitOf(n.name)}

	points, err := n.values(n.series)
	if err != nil {
		return err
	}
	var earlier []float64
	var now *float64
	for _, p := range points {
		if p.Time.Equal(r.until) {
			now = &p.Value
			continue
		}
		// No requests means no share and no percentile, not 0. And a number from a
		// time when Prometheus was not running all along is too low.
		if math.IsNaN(p.Value) || r.scrapes(p.Time) < minScrapes {
			continue
		}
		if n.requests != nil && requestsAt(n.requests, p.Time) < incident.MinRequests {
			continue
		}
		earlier = append(earlier, p.Value)
	}
	m.Earlier = len(earlier)
	if m.Earlier >= incident.MinEarlier {
		slices.Sort(earlier)
		m.Usual = &incident.Usual{
			// Always a value that occurred, not one halfway between two.
			Median:  n.toRange(earlier[(len(earlier)-1)/2]),
			Lowest:  n.toRange(earlier[0]),
			Highest: n.toRange(earlier[len(earlier)-1]),
		}
	}

	switch silence := r.silence(n.countedBy); {
	case silence != incident.NotMissing:
		// Prometheus may still have a value here, from the first of the 5 minutes.
		// It would be too low.
		m.Missing = silence
	case now == nil:
		m.Missing = incident.NoData
	case math.IsNaN(*now):
		m.Missing = incident.NoRequests
	default:
		if n.requests != nil {
			count := requestsAt(n.requests, r.until)
			m.Requests = &count
			if count < incident.MinRequests {
				m.Missing = incident.TooFewRequests
				break
			}
		}
		v := n.toRange(*now)
		m.Now = &v
	}

	order, from := []string{n.from}, map[string]*prom.Series{n.from: n.series}
	if n.requests != nil {
		order, from[qRequests] = append(order, qRequests), n.requests
	}
	if n.limit != nil {
		order, from[qLimit] = append(order, qLimit), n.limit
		m.Limit = &n.limit.Points[len(n.limit.Points)-1].Value // the newest there is
	}
	if m.Now != nil && m.Usual != nil && incident.HasOnset(n.name) {
		if m.Onset, err = r.onset(n, m); err != nil {
			return err
		}
		if m.Onset != nil {
			order, from[n.from+byMinute] = append(order, n.from+byMinute), r.minutes(n)
		}
	}
	// If it was not 0 before the onset, the first event belongs to something older.
	older := m.Onset != nil && m.Onset.Before != nil && m.Onset.Before.Highest > 0
	if m.Now != nil && n.first != nil && !older {
		m.FirstCounted = &n.first.span
		order = n.first.show(r, order, from)
	}
	return r.add(incident.Fact{Kind: incident.FactMetric, Subject: n.name, Metric: m}, order, from)
}

// silence says why numbers that service counts itself are missing now, or
// NotMissing if at least one of its pods answers.
func (r *report) silence(service string) incident.Missing {
	pods := r.pods[service]
	switch {
	case len(pods) == 0:
		return incident.MissingGone
	case !slices.ContainsFunc(pods, func(p pod) bool { return p.up }):
		return incident.MissingSilent
	}
	return incident.NotMissing
}

// sameRoute returns the series with the same method and route as s, or nil.
func sameRoute(series []prom.Series, s prom.Series) *prom.Series {
	for i, other := range series {
		if other.Labels["method"] == s.Labels["method"] && other.Labels["route"] == s.Labels["route"] {
			return &series[i]
		}
	}
	return nil
}

// requestsAt returns how many requests there were in the 5 minutes before t,
// from a series of requests per second.
func requestsAt(perSecond *prom.Series, t time.Time) int64 {
	for _, p := range perSecond.Points {
		if p.Time.Equal(t) {
			return int64(math.Round(p.Value * window.Seconds()))
		}
	}
	return 0
}

// edges are the upper edges of the histogram's buckets, in seconds, from low to
// high. The bucket above the last one is not among them.
type edges []float64

// bucketEdges reads the edges from the label "le" ("less or equal").
func bucketEdges(series []prom.Series) (edges, error) {
	var out edges
	for _, s := range series {
		edge, err := strconv.ParseFloat(s.Labels["le"], 64)
		if err != nil || math.IsNaN(edge) {
			return nil, fmt.Errorf("there is a bucket with the edge %q", s.Labels["le"])
		}
		if !math.IsInf(edge, 1) {
			out = append(out, edge)
		}
	}
	slices.Sort(out)
	return out, nil
}

// almost is how far off we expect a calculation with floats to be.
const almost = 1e-9

// around returns the edges of the bucket that v is in. v comes from
// histogram_quantile, which guesses a number between the two edges. We cannot
// know more than the edges.
//
// If the percentile is above the last edge, histogram_quantile has nothing to
// guess with, and returns the last edge itself. So that value means "more than".
func (e edges) around(v float64) incident.Range {
	last := len(e) - 1
	from := 0.0
	for _, edge := range e[:last] {
		if v <= edge*(1+almost) { // an edge belongs to the bucket below it
			return incident.Range{From: from, To: &edge}
		}
		from = edge
	}
	if v < e[last]*(1-almost) {
		return incident.Range{From: from, To: &e[last]}
	}
	return incident.Range{From: e[last]}
}

// compareBool puts false before true.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	}
	return 1
}
