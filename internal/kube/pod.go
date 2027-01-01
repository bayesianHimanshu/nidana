package kube

import (
	"regexp"
	"time"
)

// podName matches the names that Kubernetes accepts for a pod.
var podName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)

// Pod is what we need to know of a pod. Everything else Kubernetes sends, such as its
// environment variables, is never read into memory that we keep.
type Pod struct {
	Metadata struct {
		Name    string    `json:"name"`
		Created time.Time `json:"creationTimestamp"`
	} `json:"metadata"`
	Status struct {
		Containers []Container `json:"containerStatuses"`
	} `json:"status"`
}

// Container returns the container with that name. It returns false if Kubernetes does
// not say anything about it yet.
func (p Pod) Container(name string) (Container, bool) {
	for _, c := range p.Status.Containers {
		if c.Name == name {
			return c, true
		}
	}
	return Container{}, false
}

// Container is what Kubernetes says about a container.
type Container struct {
	Name     string `json:"name"`
	Restarts int    `json:"restartCount"`
	State    State  `json:"state"`
	// Last is how the container before this one ended. It is empty if there was none.
	Last State `json:"lastState"`
}

// State has at most one of its fields.
type State struct {
	Waiting *struct {
		Reason string `json:"reason"` // such as ContainerCreating
	} `json:"waiting"`
	Running    *Ran `json:"running"`
	Terminated *Ran `json:"terminated"`
}

// Ran is when a container ran, in whole seconds, rounded down.
type Ran struct {
	Started  time.Time `json:"startedAt"`
	Finished time.Time `json:"finishedAt"` // zero if it is still running
}
