package inject

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// lab is an injector with a made-up cluster.
type lab struct {
	t   *testing.T
	in  *Injector
	dir string // of the test: holds kubectl, cluster.json and the folder truth
	out *bytes.Buffer
}

// newLab returns a cluster with a healthy checkout.
func newLab(t *testing.T) *lab {
	t.Helper()
	return newLabFor(t, checkoutDiscount)
}

// newLabFor returns a cluster with a healthy service of f. The images of all faults of
// that service are on the nodes.
func newLabFor(t *testing.T, f Fault) *lab {
	t.Helper()
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(dir, "kubectl")); err != nil {
		t.Fatal(err)
	}
	l := &lab{t: t, dir: dir, out: &bytes.Buffer{}}
	l.in = testInjector(dir, l.out)
	onNodes := []string{oldImageOf(f), otherImage}
	for _, other := range Faults() {
		if other.Service == f.Service {
			onNodes = append(onNodes, imageOf(t, other))
		}
	}
	l.save(&fakeCluster{Service: f.Service, Image: oldImageOf(f), OnNodes: onNodes, ServedAfter: 2})
	return l
}

// testInjector is a real injector, with short limits and the stand-in for kubectl.
func testInjector(dir string, out io.Writer) *Injector {
	in := New(fakeConfig, filepath.Join(dir, "truth"), out)
	in.kubectl.program = filepath.Join(dir, "kubectl")
	in.limits = limits{call: 10 * time.Second, rollout: time.Second, follow: 10 * time.Second, poll: time.Millisecond}
	return in
}

// plantedImage is the image of the fault that most tests plant.
func plantedImage(t *testing.T) string { return imageOf(t, checkoutDiscount) }

func imageOf(t *testing.T, f Fault) string {
	t.Helper()
	_, tag, err := f.commitAndTag("1d8d000")
	if err != nil {
		t.Fatal(err)
	}
	return "registry.example/shop/" + f.Service + ":" + tag
}

// oldImageOf is what the service of f runs before the fault.
func oldImageOf(f Fault) string { return strings.Replace(oldImage, "checkout", f.Service, 1) }

func (l *lab) cluster() *fakeCluster {
	l.t.Helper()
	c, err := readCluster(filepath.Join(l.dir, "cluster.json"))
	if err != nil {
		l.t.Fatal(err)
	}
	return c
}

func (l *lab) save(c *fakeCluster) {
	l.t.Helper()
	if err := writeCluster(filepath.Join(l.dir, "cluster.json"), c); err != nil {
		l.t.Fatal(err)
	}
}

// change edits the made-up cluster.
func (l *lab) change(edit func(c *fakeCluster)) {
	l.t.Helper()
	c := l.cluster()
	edit(c)
	l.save(c)
}

func (l *lab) plant() {
	l.t.Helper()
	l.plantFault(checkoutDiscount)
}

func (l *lab) plantFault(f Fault) {
	l.t.Helper()
	if err := l.in.Plant(l.t.Context(), f.Name); err != nil {
		l.t.Fatalf("plant: %v", err)
	}
}

func (l *lab) revert() {
	l.t.Helper()
	if err := l.in.Revert(l.t.Context()); err != nil {
		l.t.Fatalf("revert: %v", err)
	}
}

// records returns every true cause that was saved.
func (l *lab) records() []truth.Record {
	l.t.Helper()
	files, err := filepath.Glob(filepath.Join(l.in.dir, "inc-*.json"))
	if err != nil {
		l.t.Fatal(err)
	}
	var records []truth.Record
	for _, f := range files {
		r, err := truth.Load(l.in.dir, strings.TrimSuffix(filepath.Base(f), ".json"))
		if err != nil {
			l.t.Fatal(err)
		}
		records = append(records, r)
	}
	return records
}

func (l *lab) isActive() bool {
	_, err := os.Stat(l.in.activePath())
	return err == nil
}

// wantClean checks that nothing is planted and the cluster is as it was, apart
// from the image, which must be the given one.
func (l *lab) wantClean(image string) {
	l.t.Helper()
	c := l.cluster()
	if c.Image != image {
		l.t.Errorf("%s runs %q, want %q", c.Service, c.Image, image)
	}
	if c.Record != "" || c.Served != "" {
		l.t.Errorf("the change record is still there: ConfigMap %q, served %q", c.Record, c.Served)
	}
	if l.isActive() {
		l.t.Error("active.json is still there")
	}
}

// wantError checks that err has every one of these parts.
func wantError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one with %q", parts)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("the error does not have %q:\n%v", p, err)
		}
	}
}

func TestPlantAndRevert(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	before := time.Now().Truncate(time.Second)
	l.plant()

	c := l.cluster()
	if c.Image != plantedImage(t) {
		t.Errorf("checkout runs %q, want %q", c.Image, plantedImage(t))
	}
	var changes []incident.Change
	if err := json.Unmarshal([]byte(c.Served), &changes); err != nil || len(changes) != 1 {
		t.Fatalf("fakesnow serves %q (error %v), want one change", c.Served, err)
	}
	ch := changes[0]
	_, tag := splitImage(c.Image)
	if ch.ID != "CHG0030017" || ch.ServiceID != "checkout" || ch.Kind != incident.ChangeRelease || ch.Summary == "" {
		t.Errorf("change = %+v", ch)
	}
	if len(ch.Commit) != 40 || !strings.HasPrefix(ch.Commit, tag) {
		t.Errorf("commit %q does not start with the tag %q", ch.Commit, tag)
	}
	if ch.Started.Before(before) || ch.Finished.Before(ch.Started) || ch.Finished.After(time.Now()) {
		t.Errorf("from %v to %v is not when it happened", ch.Started, ch.Finished)
	}

	records := l.records()
	if len(records) != 1 {
		t.Fatalf("%d true causes, want 1", len(records))
	}
	want := truth.Record{
		IncidentID: records[0].IncidentID, Fault: "checkout-discount", Service: "checkout", Cause: truth.BadRelease,
		ChangeID: "CHG0030017", Team: "Checkout", Planted: ch.Started,
	}
	if !reflect.DeepEqual(records[0], want) {
		t.Errorf("true cause = %+v\nwant %+v", records[0], want)
	}

	// Planting again is refused, and changes nothing.
	wantError(t, l.in.Plant(t.Context(), "checkout-discount"), "nothing was changed", "planted already")
	if !l.isActive() || l.cluster().Image != c.Image {
		t.Error("a second plant changed something")
	}

	l.revert()
	l.wantClean(oldImage)
	records = l.records()
	if len(records) != 1 || records[0].Reverted.Before(records[0].Planted) {
		t.Fatalf("true causes after the revert = %+v", records)
	}
	reverted := records[0].Reverted

	calls := len(l.cluster().Calls)
	l.revert()
	l.wantClean(oldImage)
	if got := len(l.cluster().Calls); got != calls {
		t.Errorf("the second revert ran kubectl %d times, want 0", got-calls)
	}
	if got := l.records()[0].Reverted; !got.Equal(reverted) {
		t.Errorf("the second revert moved the time from %v to %v", reverted, got)
	}
}

// TestNothingNamesTheFault looks at everything that was sent to the cluster.
func TestNothingNamesTheFault(t *testing.T) {
	t.Parallel()
	for _, f := range Faults() {
		l := newLabFor(t, f)
		l.plantFault(f)
		l.revert()
		for _, call := range l.cluster().Calls {
			for _, word := range []string{"fault", "inject", "plant", "truth", "bad", "broken", "inc-", "harmless", "decoy", "innocent", "base64", "elsewhere", "also_breaks", "cents", f.Name} {
				if strings.Contains(strings.ToLower(call), word) {
					t.Errorf("%s: %q is in: %s", f.Name, word, call)
				}
			}
		}
	}
}

func TestPlantRefuses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		edit func(c *fakeCluster)
		want string
	}{
		{"checkout is not healthy", func(c *fakeCluster) { c.Unhealthy = true }, "not healthy"},
		{"no checkout", func(c *fakeCluster) { c.Image = "" }, "has no checkout"},
		{"checkout has a tag that is no commit", func(c *fakeCluster) { c.Image, c.OnNodes = "checkout:latest", []string{"checkout:latest"} }, "not a commit"},
		{"no fakesnow", func(c *fakeCluster) { c.NoSnow = true }, "no fakesnow"},
		{"fakesnow is too old", func(c *fakeCluster) { c.OldSnow = true }, "too old"},
		{"there are extra changes already", func(c *fakeCluster) { c.Record = "[]" }, "does not know"},
		{"fakesnow does not answer", func(c *fakeCluster) { c.Fail = "--raw" }, "Unable to connect"},
		{"no cluster", func(c *fakeCluster) { c.Fail = "get" }, "Unable to connect"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t)
			l.change(tt.edit)
			before := l.cluster()
			wantError(t, l.in.Plant(t.Context(), "checkout-discount"), "nothing was changed", tt.want)
			after := l.cluster()
			if after.Image != before.Image || after.Record != before.Record || l.isActive() || len(l.records()) != 0 {
				t.Errorf("something was changed: %+v", after)
			}
		})
	}
	l := newLab(t)
	wantError(t, l.in.Plant(t.Context(), "nope"), "no fault called")
}

// TestPlantFails lets one step fail, or never return. Everything must be undone.
func TestPlantFails(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		edit func(c *fakeCluster)
		want string
	}{
		{"image missing on the node", func(c *fakeCluster) { c.OnNodes = []string{c.Image} }, "make fault-image"},
		{"the ConfigMap cannot be created", func(c *fakeCluster) { c.Fail = "create" }, "Unable to connect"},
		{"creating the ConfigMap never returns", func(c *fakeCluster) { c.Hang = "create" }, "no answer within"},
		{"fakesnow never sees the record", func(c *fakeCluster) { c.ServedAfter = 1_000_000 }, "still answers as before"},
	}
	for _, f := range Faults() {
		for _, tt := range tests {
			t.Run(f.Name+", "+tt.name, func(t *testing.T) {
				t.Parallel()
				l := newLabFor(t, f)
				l.in.limits.call, l.in.limits.follow = 2*time.Second, 2*time.Second
				l.change(tt.edit)
				wantError(t, l.in.Plant(t.Context(), f.Name), "everything was undone", tt.want)
				l.wantClean(oldImageOf(f))
				if len(l.records()) != 0 {
					t.Error("a plant that failed left a true cause")
				}
			})
		}
	}
}

// TestInterrupted presses Ctrl+C while fakesnow has not seen the record yet.
func TestInterrupted(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.change(func(c *fakeCluster) { c.ServedAfter = 1_000_000 })
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		for ; ; time.Sleep(5 * time.Millisecond) {
			c, err := readCluster(filepath.Join(l.dir, "cluster.json"))
			if err == nil && c.Record != "" || t.Context().Err() != nil {
				cancel()
				return
			}
		}
	}()
	err := l.in.Plant(ctx, "checkout-discount")
	wantError(t, err, "everything was undone", "interrupted")
	l.wantClean(oldImage)
	if len(l.records()) != 0 {
		t.Error("an interrupted plant left a true cause")
	}
}

// TestCrash kills the injector during each kubectl command in turn, before and
// after the command does its work. A revert must always clean up.
func TestCrash(t *testing.T) {
	for _, f := range Faults() {
		t.Run(f.Name+", before", func(t *testing.T) { testCrash(t, f, true) })
		t.Run(f.Name+", after", func(t *testing.T) { testCrash(t, f, false) })
	}
}

func testCrash(t *testing.T, f Fault, before bool) {
	t.Parallel()
	finished := false
	for call := 1; !finished; call++ {
		l := newLabFor(t, f)
		l.change(func(c *fakeCluster) { c.KillAt, c.KillPre = call, before })
		cmd := exec.CommandContext(t.Context(), os.Args[0])
		cmd.Env = append(os.Environ(), "INJECT_TEST_PLANT="+l.dir, "INJECT_TEST_FAULT="+f.Name)
		out, err := cmd.CombinedOutput()
		finished = err == nil // there is no such call any more, so nobody was killed
		if !finished && cmd.ProcessState.String() != "signal: killed" {
			t.Fatalf("call %d: the injector was not killed: %v\n%s", call, err, out)
		}
		c := l.cluster()
		if (c.Image != oldImageOf(f) || c.Record != "") && !l.isActive() {
			t.Errorf("call %d: the cluster was changed, but there is no active.json", call)
		}

		l.change(func(c *fakeCluster) { c.KillAt = 0 })
		l.revert()
		l.wantClean(oldImageOf(f))
		if finished && call < 8 {
			t.Errorf("only %d calls were tried; is this test still right?", call-1)
		}
	}
}

// TestRevertAfterAnotherDeploy leaves the image of someone else alone.
func TestRevertAfterAnotherDeploy(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.plant()
	l.change(func(c *fakeCluster) { c.Image = otherImage })
	l.revert()
	l.wantClean(otherImage)
	if !strings.Contains(l.out.String(), "Someone deployed another checkout in the meantime: "+otherImage) {
		t.Errorf("it does not say so:\n%s", l.out)
	}
	if records := l.records(); len(records) != 1 || records[0].Reverted.IsZero() {
		t.Errorf("true causes = %+v, want one that is reverted", records)
	}
}

// TestRevertWithoutFakesnow restores checkout although fakesnow does not answer,
// and lets a second revert finish.
func TestRevertWithoutFakesnow(t *testing.T) {
	t.Parallel()
	for _, broken := range []string{"--raw", "delete configmap", "-n nidana get deployment"} {
		for _, hang := range []bool{false, true} {
			name := broken + " fails"
			if hang {
				name = broken + " never returns"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				l := newLab(t)
				l.plant()
				l.in.limits.call, l.in.limits.follow = 2*time.Second, 2*time.Second
				l.change(func(c *fakeCluster) {
					if hang {
						c.Hang = broken
					} else {
						c.Fail = broken
					}
				})

				err := l.in.Revert(t.Context())
				wantError(t, err, "could not be confirmed as gone", "What is left to do", "delete configmap fakesnow-changes", " revert")
				if strings.Contains(err.Error(), "set image") {
					t.Errorf("the image needs nothing more, but it says:\n%v", err)
				}
				if got := l.cluster().Image; got != oldImage {
					t.Errorf("checkout runs %q, want %q", got, oldImage)
				}
				if !l.isActive() {
					t.Fatal("active.json is gone, so a second revert would do nothing")
				}
				reverted := l.records()[0].Reverted
				if reverted.IsZero() {
					t.Error("checkout is restored, but the true cause does not say when")
				}

				l.change(func(c *fakeCluster) { c.Fail, c.Hang = "", "" })
				l.revert()
				l.wantClean(oldImage)
				if got := l.records()[0].Reverted; !got.Equal(reverted) {
					t.Errorf("the second revert moved the time from %v to %v", reverted, got)
				}
			})
		}
	}
}

// TestRevertGone reverts when part of the cluster has been deleted.
func TestRevertGone(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		edit  func(c *fakeCluster)
		image string
	}{
		{"no ConfigMap", func(c *fakeCluster) { c.Record = "" }, oldImage},
		{"no namespace nidana", func(c *fakeCluster) { c.NoSnow, c.Record, c.Served = true, "", "" }, oldImage},
		{"no shop", func(c *fakeCluster) { c.Image = "" }, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t)
			l.plant()
			l.change(tt.edit)
			l.revert()
			l.wantClean(tt.image)
		})
	}
}

// TestUndoHangs has a kubectl that works until the image is changed, and never
// returns after that. The injector must stop by itself and say what to do.
func TestUndoHangs(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.in.limits = limits{call: 2 * time.Second, rollout: 100 * time.Millisecond, follow: 2 * time.Second, poll: time.Millisecond}
	l.change(func(c *fakeCluster) { c.Hang = "rollout status" })

	start := time.Now()
	err := l.in.Plant(t.Context(), "checkout-discount")
	wantError(t, err, "undoing it failed too", "no answer within", "What is left to do",
		"set image deployment/checkout checkout="+oldImage,
		"rollout status deployment/checkout",
		"delete configmap fakesnow-changes",
		"kubectl --kubeconfig '"+fakeConfig+"'")
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("it took %s", took)
	}
	if !l.isActive() {
		t.Fatal("active.json is gone, so a revert would do nothing")
	}

	l.change(func(c *fakeCluster) { c.Hang = "" })
	l.revert()
	l.wantClean(oldImage)
}

// TestKubectlLeavesAProgramBehind has a kubectl that is killed, but whose own
// child still holds the output open.
func TestKubectlLeavesAProgramBehind(t *testing.T) {
	program := filepath.Join(t.TempDir(), "kubectl")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nsleep 20 & sleep 20\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := kubectl{program: program, kubeconfig: fakeConfig}.read(t.Context(), 200*time.Millisecond, "get", "nothing")
	wantError(t, err, "no answer within 200ms")
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("it took %s", took)
	}
}

func TestStatus(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	status := func(want ...string) {
		t.Helper()
		l.out.Reset()
		if err := l.in.Status(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !strings.Contains(l.out.String(), w) {
				t.Errorf("status does not say %q:\n%s", w, l.out)
			}
		}
	}
	status("Nothing is planted")
	l.plant()
	status("checkout-discount is planted", "the planted image, healthy", "CHG0030017: served")
	l.change(func(c *fakeCluster) { c.Image = otherImage })
	status("someone deployed since")
	l.change(func(c *fakeCluster) { c.Image, c.Fail = plantedImage(t), "delete" })
	if err := l.in.Revert(t.Context()); err == nil {
		t.Fatal("no error from revert")
	}
	status("half reverted", "its old image")
}

func TestOtherKubeconfig(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.plant()
	l.in.kubectl.kubeconfig = "/other.conf"
	wantError(t, l.in.Revert(t.Context()), "planted with -kubeconfig "+fakeConfig)
}

// TestNamesMatchTheManifests keeps our names the same as in the deploy files.
func TestNamesMatchTheManifests(t *testing.T) {
	want := map[string][]string{
		"deploy/fakesnow.yaml": {
			"  name: " + snowService + "\n", "name: " + configMapName + "\n", "optional: true",
			"-extra-changes=/etc/fakesnow/" + configMapFile + "\n", "mountPath: /etc/fakesnow\n", "- name: http\n",
		},
		"deploy/kustomization.yaml":      {"namespace: " + snowNamespace + "\n"},
		"shop/deploy/kustomization.yaml": {"namespace: " + shopNamespace + "\n"},
	}
	for _, f := range Faults() {
		want["cmd/fakesnow/data.json"] = append(want["cmd/fakesnow/data.json"], `"name": "`+f.Team+`"`)
		services := append([]string{f.Service}, f.AlsoBreaks...)
		for _, h := range f.Harmless {
			services = append(services, f.serviceOf(h))
		}
		for _, service := range services {
			want["shop/deploy/"+service+".yaml"] = []string{"        - name: " + service + "\n"}
		}
	}
	for file, want := range want {
		raw, err := os.ReadFile("../../" + file)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !bytes.Contains(raw, []byte(w)) {
				t.Errorf("%s does not have %q", file, w)
			}
		}
	}
}
