// Package incident holds the plain data types shared by the agent, the
// collectors and the brief: teams, services, the dependencies between them,
// changes and incidents, and the evidence a collector finds about them.
//
// A service ID is always the service's name, such as "checkout". Kubernetes
// and Prometheus know services by that name too, so one ID works everywhere.
// It is never a ServiceNow sys_id.
//
// These types describe what anyone could look up. They never say what caused
// an incident.
package incident
