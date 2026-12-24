// Package inject plants faults in the made-up shop and restores it. There is
// one file for each fault.
//
// Only cmd/injector may import this package. The agent and the collectors
// must never see it.
package inject
