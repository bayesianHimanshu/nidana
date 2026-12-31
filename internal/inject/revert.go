package inject

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// Revert undoes the planted fault, also one that a crash left half planted. If
// it cannot finish, it keeps active.json, and a second Revert does the rest.
func (in *Injector) Revert(ctx context.Context) error {
	a, err := in.loadActive()
	if err != nil {
		return err
	}
	if a == nil {
		in.say("Nothing is planted, so there is nothing to revert.")
		return nil
	}
	if err := in.restore(ctx, a); err != nil {
		return err
	}
	in.say("Reverted.")
	return nil
}

// restore puts the old image back and then removes the change record. The shop
// comes first and does not need fakesnow. Every step may have been done already.
func (in *Injector) restore(ctx context.Context, a *active) error {
	if err := in.restoreImage(ctx, a); err != nil {
		return fmt.Errorf("could not restore %s: %w\n%s", a.Truth.Service, err, in.leftToDo(a, true))
	}
	if err := in.markReverted(a); err != nil {
		return fmt.Errorf("%s is restored, but the time could not be saved: %w\n%s", a.Truth.Service, err, in.leftToDo(a, false))
	}
	if err := in.removeRecord(ctx, a); err != nil {
		return fmt.Errorf("the image of %s needs nothing more, but change %s could not be confirmed as gone: %w\n%s",
			a.Truth.Service, a.Truth.ChangeID, err, in.leftToDo(a, false))
	}
	return truth.Remove(in.activePath())
}

// restoreImage puts the old image back, unless someone has deployed another one
// in the meantime.
func (in *Injector) restoreImage(ctx context.Context, a *active) error {
	service := a.Truth.Service
	d, err := in.getDeployment(ctx, shopNamespace, service)
	if err != nil {
		return err
	}
	if d == nil {
		in.say("The cluster has no %s any more, so there is no image to put back.", service)
		return nil
	}
	image, err := d.image(service)
	if err != nil {
		return err
	}

	switch image {
	case a.NewImage:
		in.say("Putting back %s", a.OldImage)
		if err := in.setImage(ctx, service, a.OldImage); err != nil {
			return err
		}
	case a.OldImage:
		in.say("%s has its old image already.", service)
	default:
		in.say("Someone deployed another %s in the meantime: %s. It is left alone.", service, image)
		return nil
	}
	if err := in.waitForRollout(ctx, service); err != nil {
		return err
	}
	in.say("%s runs %s.", service, a.OldImage)
	return nil
}

// markReverted notes the time in the true cause, if there is one. The first time
// counts, if this runs again.
func (in *Injector) markReverted(a *active) error {
	record, err := truth.Load(in.dir, a.Truth.IncidentID)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // it was never fully planted
	}
	if err != nil {
		return err
	}
	if !record.Reverted.IsZero() {
		return nil
	}
	record.Reverted = in.now().UTC()
	return truth.Save(in.dir, record)
}

// removeRecord deletes the change record and waits until fakesnow has followed.
func (in *Injector) removeRecord(ctx context.Context, a *active) error {
	in.say("Removing change %s. fakesnow can take a minute or two to follow.", a.Truth.ChangeID)
	if err := in.deleteRecord(ctx); err != nil {
		return err
	}
	d, err := in.getDeployment(ctx, snowNamespace, snowService)
	if err != nil {
		return err
	}
	if d == nil {
		in.say("The cluster has no fakesnow, so nothing serves the change.")
		return nil
	}
	return in.waitForRecord(ctx, a.Truth.ChangeID, a.Commit, false)
}
