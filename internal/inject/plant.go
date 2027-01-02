package inject

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// Plant releases a fault and leaves the change record of a real release. If
// anything fails, or ctx is cancelled, it undoes what it did.
func (in *Injector) Plant(ctx context.Context, name string) error {
	f, err := Find(name)
	if err != nil {
		return err
	}
	a, err := in.prepare(ctx, f)
	if err != nil {
		return fmt.Errorf("nothing was changed: %w", err)
	}

	// From here on, a crash leaves enough on disk for a revert. Create fails if
	// another injector was faster.
	if err := truth.Create(in.activePath(), a); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return errors.New("nothing was changed: another injector is planting a fault")
		}
		return errors.Join(fmt.Errorf("nothing was changed: %w", err), truth.Remove(in.activePath()))
	}
	if err := in.release(ctx, f, a); err != nil {
		in.say("Planting failed: %v", err)
		in.say("Undoing it. This can take a few minutes; please do not stop it.")
		// The undo must run to its end, also after Ctrl+C.
		if undoErr := in.undo(context.WithoutCancel(ctx), a); undoErr != nil {
			return fmt.Errorf("planting failed: %w\nundoing it failed too: %w", err, undoErr)
		}
		return fmt.Errorf("planting failed, and everything was undone: %w", err)
	}
	in.say("Planted. Incident %s, change %s.", a.Truth.IncidentID, a.Truth.ChangeID)
	if len(a.Truth.Harmless) > 0 {
		in.say("Harmless changes around it: %s. The agent sees each one from its own time on.", strings.Join(a.Truth.Harmless, ", "))
	}
	in.say("The true cause is in %s. To end it: %s", in.dir, in.revertCommand())
	return nil
}

// prepare checks that the fault can be planted, and works out everything that
// planting and reverting need. It changes nothing in the cluster.
func (in *Injector) prepare(ctx context.Context, f Fault) (*active, error) {
	if err := truth.MakeDir(in.dir); err != nil {
		return nil, err
	}
	old, err := in.loadActive()
	if err != nil {
		return nil, err
	}
	if old != nil {
		return nil, fmt.Errorf("%s is planted already, or was not cleaned up; run: %s", old.Truth.Fault, in.revertCommand())
	}

	d, err := in.getDeployment(ctx, shopNamespace, f.Service)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, fmt.Errorf("the cluster has no %s", f.Service)
	}
	if !d.healthy() {
		return nil, fmt.Errorf("%s is not healthy: %d of %d pods are up to date, and %d are available",
			f.Service, d.Status.UpdatedReplicas, d.Spec.Replicas, d.Status.AvailableReplicas)
	}
	image, err := d.image(f.Service)
	if err != nil {
		return nil, err
	}
	repository, current := splitImage(image)
	commit, tag, err := f.commitAndTag(current)
	if err != nil {
		return nil, err
	}

	highest, err := in.highestChange(ctx)
	if err != nil {
		return nil, err
	}
	number, harmless := f.changeNumbers(highest)
	return &active{
		Truth: truth.Record{
			IncidentID: "inc-" + in.now().UTC().Format("20060102T150405Z") + "-" + f.Service,
			Fault:      f.Name,
			Service:    f.Service,
			Cause:      f.Cause,
			ChangeID:   number,
			Team:       f.Team,
			AlsoBreaks: f.AlsoBreaks,
			Harmless:   harmless,

			HarmlessElsewhere: f.harmlessElsewhere(harmless),
		},
		Commit:     commit,
		Kubeconfig: in.kubectl.kubeconfig,
		OldImage:   image,
		NewImage:   repository + ":" + tag,
	}, nil
}

// highestChange checks that fakesnow can take change records, and returns the highest
// number that it has used.
func (in *Injector) highestChange(ctx context.Context) (int, error) {
	d, err := in.getDeployment(ctx, snowNamespace, snowService)
	if err != nil {
		return 0, err
	}
	if d == nil {
		return 0, errors.New("the cluster has no fakesnow; run make deploy")
	}
	mounted := false
	for _, v := range d.Spec.Template.Spec.Volumes {
		mounted = mounted || v.ConfigMap.Name == configMapName
	}
	if !mounted {
		return 0, errors.New("the fakesnow in the cluster is too old to take a change record; run make images load deploy")
	}
	exists, err := in.recordExists(ctx)
	if err != nil {
		return 0, err
	}
	if exists {
		return 0, fmt.Errorf("fakesnow has extra changes that this injector does not know, perhaps from another machine; "+
			"if nobody needs them, run: kubectl --kubeconfig %s -n %s delete configmap %s",
			quote(in.kubectl.kubeconfig), snowNamespace, configMapName)
	}

	changes, err := in.servedChanges(ctx)
	if err != nil {
		return 0, err
	}
	highest := 0
	for _, c := range changes {
		n, err := strconv.Atoi(strings.TrimPrefix(c.Number, "CHG"))
		if err != nil {
			return 0, fmt.Errorf("fakesnow has a change with the number %q", c.Number)
		}
		highest = max(highest, n)
	}
	if highest == 0 {
		return 0, errors.New("fakesnow has no changes")
	}
	return highest, nil
}

// release puts the new image in place and publishes the change records. The true
// cause comes last, so it only exists for a fault that is fully planted.
func (in *Injector) release(ctx context.Context, f Fault, a *active) error {
	if err := interrupted(ctx); err != nil {
		return err
	}
	in.say("Releasing %s", a.NewImage)
	started := in.now().UTC().Truncate(time.Second)
	if err := in.setImage(ctx, f.Service, a.NewImage); err != nil {
		return err
	}
	if err := in.waitForRollout(ctx, f.Service); err != nil {
		return fmt.Errorf("%w\nif the image is not on the nodes, run: make fault-image FAULT=%s", err, f.Name)
	}
	finished := in.now().UTC().Truncate(time.Second)

	in.say("Publishing %s. fakesnow can take a minute or two to follow.", a.changeNames())
	if err := interrupted(ctx); err != nil {
		return err
	}
	if err := in.createRecords(ctx, f.changes(a, started, finished)); err != nil {
		return err
	}
	if err := in.waitForRecord(ctx, a.Truth.ChangeID, a.Commit, true); err != nil {
		return fmt.Errorf("fakesnow does not serve the change: %w", err)
	}

	record := a.Truth
	record.Planted = started
	return truth.Save(in.dir, record)
}

// undo reverts a fault that was not fully planted. It leaves no true cause,
// because there is no incident to score.
func (in *Injector) undo(ctx context.Context, a *active) error {
	err := truth.Delete(in.dir, a.Truth.IncidentID)
	return errors.Join(in.restore(ctx, a), err) // restore the shop whatever happened to our file
}

// splitImage splits an image name at its tag.
func splitImage(image string) (repository, tag string) {
	i := strings.LastIndex(image, ":")
	if i < 0 {
		return image, ""
	}
	return image[:i], image[i+1:]
}
