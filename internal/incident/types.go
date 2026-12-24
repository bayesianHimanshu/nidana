package incident

import "time"

// Team is a group of people who own services and get paged for them.
type Team struct {
	ID     string
	Name   string
	OnCall string // how to reach whoever is on call, such as an email address
}

// Service is one part of the shop, such as checkout or the database.
//
// Its ID is the service's name, such as "checkout", because that is what
// Kubernetes and Prometheus know it by too. Every service ID in this package
// is that name. It is never a ServiceNow sys_id.
type Service struct {
	ID         string // the service name used everywhere, such as "checkout"
	Name       string // a name to show people; often the same as ID
	Importance int    // 1 is most important, 4 is least
	TeamID     string
}

// Dependency says that one service needs another to work:
// From needs To.
type Dependency struct {
	From string // service ID, such as "checkout"
	To   string // service ID, such as "payments"
}

// ChangeKind is the kind of a change.
type ChangeKind string

// The kinds of change we record.
const (
	ChangeRelease ChangeKind = "release" // new code was deployed
	ChangeConfig  ChangeKind = "config"  // a setting was changed
	ChangePolicy  ChangeKind = "policy"  // a rule was changed, such as a network or access policy
)

// Change is something someone did to a service, such as a release.
type Change struct {
	ID        string
	ServiceID string // the service name, never a ServiceNow sys_id
	Kind      ChangeKind
	Started   time.Time // when the work actually started
	Finished  time.Time // when the work actually finished
	Commit    string    // Git commit, if the change came from one
	Summary   string
}

// Incident is an alert that fired on a service and is being investigated.
type Incident struct {
	ID        string
	ServiceID string // the service name, never a ServiceNow sys_id
	AlertName string
	OpenedAt  time.Time
}
