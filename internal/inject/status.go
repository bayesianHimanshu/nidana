package inject

import (
	"context"
	"errors"
	"io/fs"

	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// List shows every fault, without asking the cluster.
func (in *Injector) List() {
	for _, f := range Faults() {
		in.say("%-20s %s", f.Name, f.Description)
	}
}

// Status shows what is planted, and what the cluster says about it. It changes
// nothing.
func (in *Injector) Status(ctx context.Context) error {
	a, err := in.loadActive()
	if err != nil {
		return err
	}
	if a == nil {
		in.say("Nothing is planted.")
		return nil
	}

	record, err := truth.Load(in.dir, a.Truth.IncidentID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		in.say("%s is only half planted. Run: %s", a.Truth.Fault, in.revertCommand())
	case err != nil:
		return err
	case record.Reverted.IsZero():
		in.say("%s is planted, as incident %s.", a.Truth.Fault, a.Truth.IncidentID)
	default:
		in.say("%s is only half reverted. Run: %s", a.Truth.Fault, in.revertCommand())
	}

	d, err := in.getDeployment(ctx, shopNamespace, a.Truth.Service)
	if err != nil {
		return err
	}
	if d == nil {
		in.say("%s: not in the cluster", a.Truth.Service)
	} else {
		image, err := d.image(a.Truth.Service)
		if err != nil {
			return err
		}
		which := "another image, which someone deployed since"
		switch image {
		case a.NewImage:
			which = "the planted image"
		case a.OldImage:
			which = "its old image"
		}
		health := "healthy"
		if !d.healthy() {
			health = "not healthy, or still changing"
		}
		in.say("%s: %s, %s (%s)", a.Truth.Service, which, health, image)
	}

	served, err := in.serves(ctx, a.Truth.ChangeID, a.Commit)
	switch {
	case err != nil:
		return err
	case served:
		in.say("Change %s: served by fakesnow", a.Truth.ChangeID)
	default:
		in.say("Change %s: not served by fakesnow", a.Truth.ChangeID)
	}
	return nil
}
