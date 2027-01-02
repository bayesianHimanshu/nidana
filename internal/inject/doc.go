// Package inject plants faults in the made-up shop and restores it. There is
// one file for each fault, and a patch with the code it needs.
//
// It changes two things in the cluster: the image of one Deployment, and a
// ConfigMap with the change record that a real release would leave. Some faults have
// records of harmless changes in there too, also of other services, for which nothing
// else changes. Before the first change it writes everything that is needed to undo
// them to active.json, so that a revert works after a crash at any moment.
//
// Only cmd/injector may import this package. The agent and the collectors
// must never see it.
package inject
