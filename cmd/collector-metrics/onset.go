package main

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/prom"
)

// This file works out when a number left the range it was in before.
//
// It looks at the same 5-minute values as "usual", but at one for every minute,
// because values of single minutes would jump around too much. The start is the
// first minute from which every value up to now is above everything before it, or
// every value is below it.
//
// "Usual" is not used to find it. Once a fault is a few minutes old, its own
// values are part of "usual", and then a start would come out far too late.
const (
	// lookBack is how far back we look minute by minute.
	lookBack = 2 * time.Hour
	// minStretch is how many values there must be since the start. One odd minute
	// is part of 5 values in a row.
	minStretch = 6
	// suddenRise is the longest it takes a sudden jump to get halfway to its new
	// level: each value is about 5 minutes, so the new part has to fill half of it.
	suddenRise = 4 * time.Minute
)

// minutes returns the series of n with one value for every minute, or nil.
func (r *report) minutes(n number) *prom.Series {
	series := r.answers[n.from+byMinute]
	for i, s := range series {
		if maps.Equal(s.Labels, n.series.Labels) {
			return &series[i]
		}
	}
	return nil
}

// history returns all values of n that we can rely on, oldest first: every 5
// minutes, and then every minute.
func (r *report) history(n number) ([]prom.Point, error) {
	minutes := r.minutes(n)
	if minutes == nil {
		return nil, nil
	}
	earlier, err := n.values(n.series)
	if err != nil {
		return nil, err
	}
	recent, err := n.values(minutes)
	if err != nil {
		return nil, err
	}
	look := r.queries[n.from+byMinute].start
	earlier = slices.DeleteFunc(earlier, func(p prom.Point) bool { return !p.Time.Before(look) })
	return slices.DeleteFunc(slices.Concat(earlier, recent), func(p prom.Point) bool {
		return math.IsNaN(p.Value) || r.scrapes(p.Time) < minScrapes
	}), nil
}

// onset says when n left the range it was in before, or why nobody can tell. It
// returns nil if nothing shows that it left one.
func (r *report) onset(n number, m *incident.Metric) (*incident.Onset, error) {
	points, err := r.history(n)
	if err != nil || len(points) == 0 {
		return nil, err
	}
	look := r.queries[n.from+byMinute].start
	c, unknown := findChange(points, look, r.until, r.oneEvent(n))
	if unknown == incident.OnsetKnown {
		return &incident.Onset{Between: c.between(), Before: &incident.Spread{Lowest: c.lowest, Highest: c.highest}}, nil
	}
	// If it looks as usual, only a clear change is worth a reason.
	if now := m.Now.From; c == nil && now >= m.Usual.Lowest.From && now <= m.Usual.Highest.From {
		return nil, nil
	}
	o := &incident.Onset{Unknown: unknown}
	if c != nil { // then it is a clear one
		o.Before = &incident.Spread{Lowest: c.lowest, Highest: c.highest}
		o.BeforeValues = max(countUsual(points[:c.start], r.until), 1)
	}
	return o, nil
}

// oneEvent returns by how much a single event, such as one failed call, changes
// the value of n now.
func (r *report) oneEvent(n number) float64 {
	if n.name != incident.MetricErrorShare {
		return 1 / window.Seconds()
	}
	requests := sameRoute(r.answers[qRequests], *n.series)
	if requests == nil {
		return math.Inf(1) // then nothing is clear
	}
	return 1 / float64(requestsAt(requests, r.until)) // 1/0 is infinite too
}

// findChange looks for the first value of the stretch that leads to until. The
// points from look on are one minute apart, unless some are missing.
//
// It returns nil if there is no clear change. If there is one, it can still be
// unknown when it began.
func findChange(points []prom.Point, look, until time.Time, oneEvent float64) (*change, incident.UnknownOnset) {
	for i := 1; i < len(points); i++ {
		before, since := points[:i], points[i:]
		if lowest(since) <= highest(before) && highest(since) >= lowest(before) {
			continue // some of them are in the range from before
		}
		few := countUsual(before, until) < incident.MinEarlier
		early := !points[i].Time.After(look)
		var c *change
		if len(since) >= minStretch {
			c = newChange(points, i)
		}
		switch {
		case (few || early) && (c == nil || !c.clear(oneEvent)):
			continue // after a few values, almost anything looks new
		case few:
			return c, incident.OnsetTooFew
		case early:
			return c, incident.OnsetEarlier
		case c == nil && !hasGap(points[i-1:], until):
			return nil, incident.OnsetTooRecent
		case c != nil && !c.clear(oneEvent):
			return nil, incident.OnsetTooFaint
		case hasGap(points[i-1:], until):
			return c, incident.OnsetGap
		}
		return c, incident.OnsetKnown
	}
	return nil, incident.OnsetInAndOut
}

// countUsual returns how many of the points are also among the values every 5
// minutes. The others overlap with them, so they add little.
func countUsual(points []prom.Point, until time.Time) int {
	n := 0
	for _, p := range points {
		if until.Sub(p.Time)%window == 0 {
			n++
		}
	}
	return n
}

// hasGap reports whether a minute is missing between the first point and until.
func hasGap(points []prom.Point, until time.Time) bool {
	return until.Sub(points[0].Time) != time.Duration(len(points)-1)*time.Minute
}

// change is a number that left its range: points[start] is the first value
// outside.
type change struct {
	points          []prom.Point
	start           int
	lowest, highest float64 // of the values before the start
	middle          float64 // the middle one of the values before the start
	edge            float64 // the end of the range where it left
	level           float64 // how high or low it went, and still is
}

// newChange needs at least minStretch values from start on.
func newChange(points []prom.Point, start int) *change {
	before, since := points[:start], points[start:]
	c := &change{points: points, start: start, lowest: lowest(before), highest: highest(before), middle: middle(before)}
	c.edge = c.highest
	if since[0].Value < c.lowest {
		c.edge = c.lowest
	}
	// The first 5 values are partly about the time before the start. The last ones
	// count on their own too: it must still be outside, not only have been.
	settled := since[minStretch-1:]
	recent := settled[max(0, len(settled)-minStretch):]
	c.level = middle(settled)
	if now := middle(recent); math.Abs(now-c.edge) < math.Abs(c.level-c.edge) {
		c.level = now
	}
	return c
}

// clear reports whether the number moved too far for chance. It must have gone at
// least as far past the edge as the edge is from the middle. And it must have gone
// 3 times as far as it would by chance alone: if 9 events are expected, it is
// normal to count 3 more or fewer, which is the square root of 9.
func (c *change) clear(oneEvent float64) bool {
	past := math.Abs(c.level - c.edge)
	events := max(c.level, c.edge) / oneEvent
	return past >= math.Abs(c.edge-c.middle) && past >= 3*math.Sqrt(events)*oneEvent
}

// reached returns the index of the first value at least halfway to the new level.
// The very first value outside can be chance.
func (c *change) reached() int {
	i := c.start
	for math.Abs(c.points[i].Value-c.edge) < math.Abs(c.level-c.edge)/2 {
		i++
	}
	return i
}

// rise returns how long it took from the first value outside to there.
func (c *change) rise() time.Duration {
	return c.points[c.reached()].Time.Sub(c.points[c.start].Time)
}

// between returns the two times that the start lies between.
func (c *change) between() *incident.Span {
	// Early enough: the last value on the usual side of the middle one.
	last := c.start - 1
	for last > 0 && (c.points[last].Value > c.middle) == (c.level > c.middle) && c.points[last].Value != c.middle {
		last--
	}
	// That value is about the 5 minutes before it, and the start can hide in any
	// of them. What happened just before them may only have been collected in them.
	after := c.points[last].Time.Add(-window - scrapeInterval)
	// A rise begins before it shows, so we go back further by as long as it took. A
	// slow one hides for longest, because it is so faint at first.
	rise := c.rise()
	if rise > suddenRise {
		rise *= 2
	}
	return &incident.Span{After: after.Add(-rise), By: c.points[c.reached()].Time}
}

func compareValues(a, b prom.Point) int { return cmp.Compare(a.Value, b.Value) }

func lowest(points []prom.Point) float64  { return slices.MinFunc(points, compareValues).Value }
func highest(points []prom.Point) float64 { return slices.MaxFunc(points, compareValues).Value }

// middle returns the middle value. If there are two, it is the lower one.
func middle(points []prom.Point) float64 {
	return slices.SortedFunc(slices.Values(points), compareValues)[(len(points)-1)/2].Value
}
