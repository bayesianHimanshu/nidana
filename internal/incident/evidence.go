package incident

import (
	"encoding/json"
	"time"
)

// FactKind says what a Fact is about.
type FactKind string

// The kinds of fact collectors report.
const (
	FactChange FactKind = "change" // something was changed on the service
	FactOwner  FactKind = "owner"  // a team owns the service
	FactState  FactKind = "state"  // whether a pod of the service answers Prometheus
	FactMetric FactKind = "metric" // one of the service's numbers, now and usually
	FactLog    FactKind = "log"    // the log of a container, or one message in it
)

// Fact is one thing a collector found, in fields that plain code can compare
// without reading any prose. What the other fields hold depends on Kind:
//
//	Kind    Subject                      Value                              Time                            End
//	change  its number, "CHG0030008"     "release", "config" or "policy"    when the work actually started  when it finished, null if still in progress
//	owner   the team's name, "Checkout"  on-call contact, empty if not set  when we looked it up            always null: ownership is current
//	state   the pod's name               one of the State constants         the moment it is about          always null
//	metric  one of the Metric constants  always empty: see the field Metric  the end of the 5 minutes "now"  always null
//
//	log     the pod's name, or empty     one of the Log constants           the first line of a message, the start  the last line of a message, the
//	        if there is none                                                of what a log covers, or when we       end of what a log covers, or null
//	                                                                        looked if there is no log
//
// The fields State, Metric and Log are only sent for the kinds with those names.
// So the other kinds look the same as before these were added.
type Fact struct {
	Kind FactKind `json:"kind"`
	// ServiceID is the service's name, such as "checkout", which Kubernetes
	// and Prometheus use too. It is never a ServiceNow sys_id.
	ServiceID string    `json:"service_id"`
	Subject   string    `json:"subject"`
	Value     string    `json:"value"`
	Time      time.Time `json:"time"`
	// End is a pointer so that it can be null. It is always sent, even when
	// null, so that "no end" can be told apart from "the sender left it out".
	End    *time.Time `json:"end"`
	State  *State     `json:"state,omitempty"`
	Metric *Metric    `json:"metric,omitempty"`
	Log    *Log       `json:"log,omitempty"`
}

// Evidence is one Fact, together with where it came from, so that anyone can
// check it.
type Evidence struct {
	// ID is left empty by collectors. The agent's side assigns it for each run.
	ID        string    `json:"id"`
	Collector string    `json:"collector"` // the name of the collector that found it
	Query     string    `json:"query"`     // what the collector asked its source
	Observed  time.Time `json:"observed"`  // when the source answered
	Fact      Fact      `json:"fact"`
	// Raw is the source's own record. If it took more than one record to
	// establish the fact, Raw is an object holding each of them. IDs inside it are the
	// source's, so this is where a ServiceNow sys_id can appear.
	Raw json.RawMessage `json:"raw"`
}
