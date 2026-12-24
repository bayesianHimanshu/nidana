package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/snow"
)

// owners finds the team that owns a service. It implements
// collector.Collector.
type owners struct {
	snow *snow.Client
	now  func() time.Time // the clock; tests replace it
}

func (o *owners) Name() string { return "owners" }

// Collect returns the team that owns req.Service and its on-call contact.
//
// It does not filter by req.Since and req.Until, although the HTTP layer
// checks them as it does for every collector. Ownership is current: the
// agent needs to know who can act now, not who owned the service back then.
//
// If the service has no team set, the result is empty. If the team has no
// on-call contact, the team is still reported, with an empty contact.
func (o *owners) Collect(ctx context.Context, req collector.Request) ([]incident.Evidence, error) {
	svc, found, err := o.snow.FindService(ctx, req.Service)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, collector.ErrUnknownService
	}
	if svc.SupportGroup == nil {
		return nil, fmt.Errorf("the record for %s has no support_group field, so we cannot tell who owns it", req.Service)
	}
	teamID := string(*svc.SupportGroup)
	if teamID == "" {
		return nil, nil // we looked, and no team is set
	}

	q := snow.Query{Table: "sys_user_group", Where: []snow.Condition{
		{Field: "sys_id", Op: "=", Value: teamID},
	}}
	records, err := o.snow.List(ctx, q)
	if err != nil {
		return nil, err
	}
	observed := o.now().UTC()

	// A sys_id is unique, and the service says this team exists.
	if len(records) != 1 {
		return nil, fmt.Errorf("%s is owned by team %s, but ServiceNow returned %d teams with that ID, not 1", req.Service, teamID, len(records))
	}
	t, err := parseTeam(records[0])
	if err != nil {
		return nil, err
	}
	if t.sysID != teamID {
		return nil, fmt.Errorf("asked ServiceNow for team %s but got %s; it may have ignored the filter", teamID, t.sysID)
	}

	// The service record says which team, and the team record says who they
	// are. It takes both to prove who owns the service.
	raw, err := json.Marshal(map[string]json.RawMessage{"service": svc.Raw, "team": records[0]})
	if err != nil {
		return nil, fmt.Errorf("combining the raw records: %w", err)
	}

	return []incident.Evidence{{
		Collector: o.Name(),
		Query:     svc.Query.String() + " then " + q.String(),
		Observed:  observed,
		Fact: incident.Fact{
			Kind:      incident.FactOwner,
			ServiceID: req.Service,
			Subject:   t.name,
			Value:     t.contact,
			Time:      observed,
		},
		Raw: raw,
	}}, nil
}

// team holds the parts of a sys_user_group record we use.
type team struct {
	sysID   string
	name    string
	contact string // empty if the team has none
}

// parseTeam reads one sys_user_group record.
func parseTeam(raw json.RawMessage) (team, error) {
	var r struct {
		SysID string  `json:"sys_id"`
		Name  string  `json:"name"`
		Email *string `json:"email"` // a pointer, to tell a missing field (nil) from an empty one
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return team{}, fmt.Errorf("reading a team record: %w", err)
	}
	if r.Name == "" {
		return team{}, errors.New("the team record has no name")
	}
	if r.Email == nil {
		return team{}, fmt.Errorf("the record for team %s has no email field, so we cannot tell if it has a contact", r.Name)
	}
	return team{sysID: r.SysID, name: r.Name, contact: *r.Email}, nil
}
