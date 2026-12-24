package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/snow"
)

// changes finds the changes made to one service. It implements
// collector.Collector.
type changes struct {
	snow *snow.Client
	now  func() time.Time // the clock; tests replace it
}

func (c *changes) Name() string { return "changes" }

// Collect returns the changes to req.Service whose actual work overlaps the
// time from req.Since to req.Until, newest first. Both ends are included.
//
// It looks only at the service it was asked about, not at the services that
// one depends on.
func (c *changes) Collect(ctx context.Context, req collector.Request) ([]incident.Evidence, error) {
	// Changes point to a service by its sys_id, so look that up first.
	svc, found, err := c.snow.FindService(ctx, req.Service)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, collector.ErrUnknownService
	}

	// We do not ask for work_end>=since. A change still in progress has an
	// empty work_end, so that filter would hide it, and it may be the one that
	// matters most. We ask for everything that started in time and drop what
	// finished too early ourselves.
	q := snow.Query{Table: "change_request", Where: []snow.Condition{
		{Field: "cmdb_ci", Op: "=", Value: svc.SysID},
		{Field: "work_start", Op: "<=", Value: snow.FormatTime(req.Until)},
	}}
	records, err := c.snow.List(ctx, q)
	if err != nil {
		return nil, err
	}
	observed := c.now().UTC()

	// ServiceNow keeps whole seconds, so compare with whole seconds. Rounding
	// since down can only include a change, never hide one.
	since := req.Since.Truncate(time.Second)

	var evidence []incident.Evidence
	for _, raw := range records {
		ch, err := parseChange(raw)
		if err != nil {
			return nil, err
		}
		// ServiceNow ignores filters it does not understand, so check that
		// each record is one we asked for.
		if ch.serviceID != svc.SysID {
			return nil, fmt.Errorf("%s belongs to another service; ServiceNow may have ignored the filter", ch.number)
		}
		if ch.started.After(req.Until) {
			return nil, fmt.Errorf("%s started after the time window; ServiceNow may have ignored the filter", ch.number)
		}
		if !ch.finished.IsZero() && ch.finished.Before(since) {
			continue // finished before the window; we never asked ServiceNow to leave these out
		}

		var end *time.Time // nil while the work is still in progress
		if !ch.finished.IsZero() {
			end = &ch.finished
		}

		evidence = append(evidence, incident.Evidence{
			Collector: c.Name(),
			Query:     q.String(),
			Observed:  observed,
			Fact: incident.Fact{
				Kind:      incident.FactChange,
				ServiceID: req.Service,
				Subject:   ch.number,
				Value:     ch.category,
				Time:      ch.started,
				End:       end,
			},
			Raw: raw,
		})
	}

	slices.SortFunc(evidence, func(a, b incident.Evidence) int {
		return cmp.Or(
			b.Fact.Time.Compare(a.Fact.Time),            // newest first
			cmp.Compare(b.Fact.Subject, a.Fact.Subject), // then highest number first
		)
	})
	return evidence, nil
}

// change holds the parts of a change_request record we use.
type change struct {
	number    string
	serviceID string // the sys_id of the service
	category  string
	started   time.Time
	finished  time.Time // zero if the work has not finished
}

// parseChange reads one change_request record. It fails if the record lacks
// anything we need to decide whether it is in the window.
func parseChange(raw json.RawMessage) (change, error) {
	var r struct {
		Number    string         `json:"number"`
		Service   snow.Reference `json:"cmdb_ci"`
		Category  string         `json:"category"`
		WorkStart string         `json:"work_start"`
		WorkEnd   *string        `json:"work_end"` // a pointer, to tell a missing field (nil) from an empty one
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return change{}, fmt.Errorf("reading a change record: %w", err)
	}
	if r.Number == "" {
		return change{}, errors.New("a change record has no number")
	}

	ch := change{number: r.Number, serviceID: string(r.Service), category: r.Category}
	var err error
	if ch.started, err = snow.ParseTime(r.WorkStart); err != nil {
		return change{}, fmt.Errorf("%s: work_start: %w", r.Number, err)
	}
	if r.WorkEnd == nil {
		return change{}, fmt.Errorf("%s: the record has no work_end field, so we cannot tell if the work finished", r.Number)
	}
	if *r.WorkEnd == "" {
		return ch, nil // still in progress
	}
	if ch.finished, err = snow.ParseTime(*r.WorkEnd); err != nil {
		return change{}, fmt.Errorf("%s: work_end: %w", r.Number, err)
	}
	if ch.finished.Before(ch.started) {
		return change{}, fmt.Errorf("%s: the work finished before it started", r.Number)
	}
	return ch, nil
}
