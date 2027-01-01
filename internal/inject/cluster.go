package inject

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// Names in the cluster. None of them may hint at a planted fault. They must
// match deploy/fakesnow.yaml and shop/deploy, and a test checks that.
const (
	shopNamespace = "shop"
	snowNamespace = "nidana"
	snowService   = "fakesnow"
	configMapName = "fakesnow-changes"
	configMapFile = "changes.json"
)

// deployment has the parts of a Kubernetes Deployment that we use.
type deployment struct {
	Metadata struct {
		Generation int64 `json:"generation"` // goes up when the spec changes
	} `json:"metadata"`
	Spec struct {
		Replicas int `json:"replicas"` // how many pods there should be
		Template struct {
			Spec struct {
				Containers []struct {
					Name  string `json:"name"`
					Image string `json:"image"`
				} `json:"containers"`
				Volumes []struct {
					ConfigMap struct {
						Name string `json:"name"`
					} `json:"configMap"`
				} `json:"volumes"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration int64 `json:"observedGeneration"` // the spec that this status is about
		Replicas           int   `json:"replicas"`
		UpdatedReplicas    int   `json:"updatedReplicas"`
		AvailableReplicas  int   `json:"availableReplicas"`
	} `json:"status"`
}

// healthy reports whether every pod runs the current spec and is available, and
// no pod of an older one is left.
func (d *deployment) healthy() bool {
	return d.Spec.Replicas > 0 &&
		d.Status.ObservedGeneration >= d.Metadata.Generation &&
		d.Status.Replicas == d.Spec.Replicas &&
		d.Status.UpdatedReplicas == d.Spec.Replicas &&
		d.Status.AvailableReplicas == d.Spec.Replicas
}

// image returns the image of a container.
func (d *deployment) image(container string) (string, error) {
	for _, c := range d.Spec.Template.Spec.Containers {
		if c.Name == container {
			return c.Image, nil
		}
	}
	return "", fmt.Errorf("the deployment has no container %q", container)
}

// getDeployment returns a Deployment, or nil if it or its namespace does not exist.
func (in *Injector) getDeployment(ctx context.Context, namespace, name string) (*deployment, error) {
	out, err := in.kubectl.read(ctx, in.limits.call, "-n", namespace, "get", "deployment", name, "--ignore-not-found", "-o", "json")
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(out))) == 0 {
		return nil, nil
	}
	var d deployment
	if err := json.Unmarshal(out, &d); err != nil {
		return nil, fmt.Errorf("reading deployment %s: %w", name, err)
	}
	return &d, nil
}

// setImage changes the image of a service, and nothing else.
func (in *Injector) setImage(ctx context.Context, service, image string) error {
	return in.kubectl.change(ctx, in.limits.call, nil,
		"-n", shopNamespace, "set", "image", "deployment/"+service, service+"="+image)
}

// waitForRollout waits until every pod of a service runs its current image.
func (in *Injector) waitForRollout(ctx context.Context, service string) error {
	// kubectl has a limit of its own, and then says why it is not ready. Ours is
	// for a kubectl that does not keep to it.
	_, err := in.kubectl.read(ctx, in.limits.rollout+in.limits.call,
		"-n", shopNamespace, "rollout", "status", "deployment/"+service, "--timeout="+in.limits.rollout.String())
	return err
}

// recordExists reports whether the ConfigMap with extra changes is there.
func (in *Injector) recordExists(ctx context.Context) (bool, error) {
	out, err := in.kubectl.read(ctx, in.limits.call, "-n", snowNamespace, "get", "configmap", configMapName, "--ignore-not-found", "-o", "name")
	return len(strings.TrimSpace(string(out))) > 0, err
}

// createRecords creates the ConfigMap that makes fakesnow serve these changes.
func (in *Injector) createRecords(ctx context.Context, changes []incident.Change) error {
	list, err := json.MarshalIndent(changes, "", "  ")
	if err != nil {
		return err
	}
	manifest, err := json.Marshal(map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]string{"name": configMapName, "namespace": snowNamespace},
		"data":       map[string]string{configMapFile: string(list) + "\n"},
	})
	if err != nil {
		return err
	}
	return in.kubectl.change(ctx, in.limits.call, manifest, "-n", snowNamespace, "create", "-f", "-")
}

// deleteRecords deletes the ConfigMap, and so all changes in it. If it is not there, or its namespace is
// not, that is fine.
func (in *Injector) deleteRecords(ctx context.Context) error {
	err := in.kubectl.change(ctx, in.limits.call, nil, "-n", snowNamespace, "delete", "configmap", configMapName, "--ignore-not-found")
	// In case kubectl does not count a missing namespace as "not found" here.
	if err != nil && strings.Contains(err.Error(), "(NotFound)") {
		return nil
	}
	return err
}

// snowChange is a change as fakesnow serves it.
type snowChange struct {
	Number string `json:"number"`
	Commit string `json:"u_git_commit"`
}

// servedChanges asks fakesnow for all changes. The request goes through the
// Kubernetes API, so it needs no port on this machine.
func (in *Injector) servedChanges(ctx context.Context) ([]snowChange, error) {
	out, err := in.kubectl.read(ctx, in.limits.call, "get", "--raw",
		"/api/v1/namespaces/"+snowNamespace+"/services/"+snowService+":http/proxy/api/now/table/change_request?sysparm_fields=number,u_git_commit")
	if err != nil {
		return nil, err
	}
	var answer struct {
		Result []snowChange `json:"result"`
	}
	if err := json.Unmarshal(out, &answer); err != nil {
		return nil, fmt.Errorf("reading fakesnow's answer: %w", err)
	}
	if answer.Result == nil {
		return nil, errors.New(`fakesnow's answer has no "result" list`)
	}
	return answer.Result, nil
}

// serves reports whether fakesnow serves the change with this number and commit.
func (in *Injector) serves(ctx context.Context, number, commit string) (bool, error) {
	changes, err := in.servedChanges(ctx)
	if err != nil {
		return false, err
	}
	for _, c := range changes {
		if c.Number == number && c.Commit == commit {
			return true, nil
		}
	}
	return false, nil
}

// waitForRecord waits until fakesnow serves the change, or, if want is false,
// until it does not. The others in the ConfigMap need no check of their own:
// Kubernetes replaces the whole file at once, and fakesnow takes all of it or none.
// It keeps trying if fakesnow does not answer, up to the limit.
func (in *Injector) waitForRecord(ctx context.Context, number, commit string, want bool) error {
	limited, cancel := context.WithTimeout(ctx, in.limits.follow)
	defer cancel()
	problem := errors.New("fakesnow still answers as before")
	for {
		served, err := in.serves(limited, number, commit)
		switch {
		case err == nil && served == want:
			return nil
		case err != nil && limited.Err() == nil:
			problem = err // the latest real one, not that our own time ran out
		}
		select {
		case <-time.After(in.limits.poll):
		case <-limited.Done():
			if err := interrupted(ctx); err != nil {
				return err
			}
			return fmt.Errorf("gave up after %s: %w", in.limits.follow, problem)
		}
	}
}
