package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/prom"
)

// Limits on the answer. Together they stay below what internal/collect reads.
// More than this is an error: cutting something off could mislead.
const (
	maxFacts = 100
	maxRaw   = 72 << 10 // bytes for one fact; a day of one series is about 11 KB, 2 hours by the minute 4 KB, and 2 hours as collected 11 KB
)

// metrics reports a service's state and numbers. It implements
// collector.Collector.
type metrics struct {
	prom *prom.Client
	now  func() time.Time // the clock; tests replace it
}

func (m *metrics) Name() string { return "metrics" }

// Collect returns the state of req.Service at req.Until, and its numbers for the
// 5 minutes before that, next to what they usually are since req.Since.
//
// A service that Prometheus has seen in the last 7 days but that is silent or
// gone now is an answer, not an error.
func (m *metrics) Collect(ctx context.Context, req collector.Request) ([]incident.Evidence, error) {
	// Whole seconds: Prometheus rounds the times in its answers, and we compare
	// them with ours.
	req.Until = req.Until.Truncate(time.Second)
	ctx, cancel := context.WithTimeout(ctx, totalTimeout)
	defer cancel()
	queries := newQueries(req)
	answers, err := ask(ctx, m.prom, queries)
	if err != nil {
		return nil, err
	}
	r := &report{
		service: req.Service, until: req.Until.UTC(), observed: m.now().UTC(),
		queries: queries, answers: answers,
	}
	if err := r.readStates(); err != nil {
		return nil, err
	}
	if err := r.addStates(); err != nil {
		return nil, err
	}
	numbers, err := r.numbers()
	if err != nil {
		return nil, err
	}
	if err := r.findFirst(ctx, m.prom, numbers); err != nil {
		return nil, err
	}
	for _, n := range numbers {
		if err := r.addNumber(n); err != nil {
			return nil, err
		}
	}
	return r.evidence, nil
}

// report turns the answers for one request into evidence.
type report struct {
	service         string
	until, observed time.Time
	queries         map[string]query
	answers         map[string][]prom.Series

	pods     map[string][]pod // the pods there are now, by service
	evidence []incident.Evidence
}

// add adds one fact, and the series it is based on, by the name of their query.
func (r *report) add(f incident.Fact, order []string, from map[string]*prom.Series) error {
	f.ServiceID, f.Time = r.service, r.until
	// Never send what internal/collect would refuse: this error says more.
	if err := f.Check(); err != nil {
		return fmt.Errorf("working out the answer: %w", err)
	}
	if len(r.evidence) == maxFacts {
		return fmt.Errorf("there are more than %d facts about %s", maxFacts, r.service)
	}

	var asked []string
	raw := map[string]json.RawMessage{} // null if Prometheus had nothing
	for _, name := range order {
		// Two series can come from the same query.
		if q := r.queries[name].String(); !slices.Contains(asked, q) {
			asked = append(asked, q)
		}
		raw[name] = nil
		if s := from[name]; s != nil {
			raw[name] = s.Raw
		}
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return fmt.Errorf("combining the raw answers: %w", err)
	}
	if len(encoded) > maxRaw {
		return fmt.Errorf("the answer of Prometheus behind one fact (%s) is bigger than %d bytes", f.Subject, maxRaw)
	}
	r.evidence = append(r.evidence, incident.Evidence{
		Collector: "metrics", Query: strings.Join(asked, " and "), Observed: r.observed, Fact: f, Raw: encoded,
	})
	return nil
}
