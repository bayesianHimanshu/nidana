package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/prom"
)

// What we know about how Prometheus collects, from monitoring/prometheus.yml.
const (
	scrapeInterval = 15 * time.Second
	// maxAge is how old the newest value may be. It allows for 3 failed attempts.
	maxAge = 4 * scrapeInterval
	// Of the 20 values Prometheus should collect in 5 minutes, we want at least
	// 16. With fewer, it was not running for a part of them, and rates would come
	// out too low.
	minScrapes = 16
)

// pod is a pod that exists now, as Prometheus sees it.
type pod struct {
	name   string
	up     bool // it answered the last time Prometheus asked
	series *prom.Series
}

// readStates finds out which pods every service has now, and whether each of
// them answers. It returns an error if Prometheus itself seems to be blind.
func (r *report) readStates() error {
	scraped := map[string]time.Time{} // by service and pod
	var newest time.Time
	for _, s := range r.answers[qScraped] {
		at, err := asTime(s.Points[0].Value)
		if err != nil {
			return err
		}
		scraped[s.Labels["service"]+"/"+s.Labels["pod"]] = at
		if at.After(newest) {
			newest = at
		}
	}
	at := r.until.Format(time.RFC3339)
	if newest.IsZero() {
		return fmt.Errorf("no data about any service of the shop at %s, so Prometheus cannot say anything about %s", at, r.service)
	}
	if age := r.until.Sub(newest); age > maxAge {
		return fmt.Errorf("the newest data about the shop is %s older than %s, so Prometheus cannot say how %s was then", age.Round(time.Second), at, r.service)
	}
	if n := r.scrapes(r.until); n < minScrapes {
		return fmt.Errorf("in the 5 minutes before %[2]s, Prometheus collected data only %[1]d times, not about 20 times, so its rates would be too low; it may have started recently", n, at)
	}

	r.pods = map[string][]pod{}
	for i, s := range r.answers[qUp] {
		service, name, value := s.Labels["service"], s.Labels["pod"], s.Points[0].Value
		if service == "" || name == "" || (value != 0 && value != 1) {
			return fmt.Errorf("the answer of Prometheus for up has a series we do not understand: %s", s.Raw)
		}
		if r.until.Sub(scraped[service+"/"+name]) > maxAge {
			continue // an old value; Prometheus no longer collects from this pod
		}
		if slices.ContainsFunc(r.pods[service], func(p pod) bool { return p.name == name }) {
			return fmt.Errorf("the pod %s is in Prometheus more than once", name)
		}
		r.pods[service] = append(r.pods[service], pod{name: name, up: value == 1, series: &r.answers[qUp][i]})
	}
	return nil
}

// scrapes returns how often Prometheus collected in the 5 minutes before t.
func (r *report) scrapes(t time.Time) int {
	for _, query := range []string{qCoverage, qCoverage + byMinute} {
		for _, s := range r.answers[query] { // at most one
			for _, p := range s.Points {
				if p.Time.Equal(t) {
					return int(p.Value)
				}
			}
		}
	}
	return 0
}

// addStates adds one fact for each pod the service has now. If it has none, it
// adds one for the pod that was seen last. Older pods are no news: every release
// replaces them.
func (r *report) addStates() error {
	pods := slices.Clone(r.pods[r.service])
	slices.SortFunc(pods, func(a, b pod) int { return strings.Compare(a.name, b.name) })
	for _, p := range pods {
		state := incident.State{LastSeen: r.until, LastAnswered: &r.until}
		value := incident.StateAnswering
		from := map[string]*prom.Series{qUp: p.series}
		order := []string{qUp}
		if !p.up {
			value = incident.StateNotAnswering
			answered := find(r.answers[qLastAnswered], p.name)
			var err error
			if state.LastAnswered, err = lastTime(answered); err != nil {
				return err
			}
			from[qLastAnswered] = answered
			order = append(order, qLastAnswered)
		}
		fact := incident.Fact{Kind: incident.FactState, Subject: p.name, Value: value, State: &state}
		if err := r.add(fact, order, from); err != nil {
			return err
		}
	}
	if len(pods) > 0 {
		return nil
	}

	var last *prom.Series
	for i, s := range r.answers[qLastSeen] {
		if last == nil || s.Points[0].Value > last.Points[0].Value {
			last = &r.answers[qLastSeen][i]
		}
	}
	if last == nil {
		return collector.ErrUnknownService
	}
	name := last.Labels["pod"]
	seen, err := lastTime(last)
	if err != nil {
		return err
	}
	lastAnswer := find(r.answers[qLastAnswered], name)
	answered, err := lastTime(lastAnswer)
	if err != nil {
		return err
	}
	// Prometheus's answer for up has nothing about the service. That is why it is
	// one of the queries here, with null as its raw answer.
	return r.add(incident.Fact{
		Kind: incident.FactState, Subject: name, Value: incident.StateGone,
		State: &incident.State{LastSeen: *seen, LastAnswered: answered},
	}, []string{qUp, qLastSeen, qLastAnswered}, map[string]*prom.Series{qLastSeen: last, qLastAnswered: lastAnswer})
}

// find returns the series of one pod, or nil.
func find(series []prom.Series, pod string) *prom.Series {
	for i, s := range series {
		if s.Labels["pod"] == pod {
			return &series[i]
		}
	}
	return nil
}

// lastTime returns the time that is the value of s, or nil if s is nil.
func lastTime(s *prom.Series) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	t, err := asTime(s.Points[0].Value)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// asTime turns the seconds since 1970 into a time.
func asTime(seconds float64) (time.Time, error) {
	if math.IsNaN(seconds) || seconds <= 0 || seconds > 1e11 {
		return time.Time{}, fmt.Errorf("got %v from Prometheus as a time", seconds)
	}
	return time.UnixMilli(int64(seconds * 1000)).UTC(), nil
}
