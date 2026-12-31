package inject

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// Injector plants and reverts faults in one cluster.
type Injector struct {
	dir     string    // for active.json and the true causes
	out     io.Writer // tells the person at the keyboard what happens
	kubectl kubectl
	limits  limits
	now     func() time.Time // the clock
}

// limits says how long we wait. Every call and every wait has a limit, also
// while undoing something.
type limits struct {
	call    time.Duration // one kubectl command
	rollout time.Duration // new pods, until they are ready
	follow  time.Duration // fakesnow, until it has followed a change to the ConfigMap
	poll    time.Duration // the pause between two looks at fakesnow
}

// New returns an injector for the cluster in the file kubeconfig. It keeps its
// own files in dir, and says what it does on out.
func New(kubeconfig, dir string, out io.Writer) *Injector {
	return &Injector{
		dir:     dir,
		out:     out,
		kubectl: kubectl{program: "kubectl", kubeconfig: kubeconfig},
		// Kubernetes updates a mounted ConfigMap about once a minute, and can
		// look at a copy that is a minute old, so 3 minutes is enough.
		limits: limits{call: 30 * time.Second, rollout: 2 * time.Minute, follow: 3 * time.Minute, poll: 3 * time.Second},
		now:    time.Now,
	}
}

// active is the fault that is planted, or half planted. It is written before the
// first change to the cluster and deleted after the last one is undone.
type active struct {
	Truth      truth.Record `json:"truth"` // saved on its own once the fault is fully planted
	Commit     string       `json:"commit"`
	Kubeconfig string       `json:"kubeconfig"`
	OldImage   string       `json:"old_image"`
	NewImage   string       `json:"new_image"`
}

func (in *Injector) activePath() string { return filepath.Join(in.dir, truth.ActiveFile) }

// loadActive returns the planted fault, or nil if there is none.
func (in *Injector) loadActive() (*active, error) {
	raw, err := os.ReadFile(in.activePath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a active
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("reading %s: %w", in.activePath(), err)
	}
	if a.Kubeconfig != in.kubectl.kubeconfig {
		return nil, fmt.Errorf("the fault was planted with -kubeconfig %s, not %s; use that one", a.Kubeconfig, in.kubectl.kubeconfig)
	}
	return &a, nil
}

func (in *Injector) say(format string, args ...any) {
	_, _ = fmt.Fprintf(in.out, format+"\n", args...) // nothing useful to do if nobody can read it
}

// leftToDo returns the commands that finish an undo by hand. image is false if
// the image needs nothing any more.
func (in *Injector) leftToDo(a *active, image bool) string {
	service := a.Truth.Service
	k := "  kubectl --kubeconfig " + quote(a.Kubeconfig)
	lines := []string{"What is left to do. Try this first; it is safe to repeat:", "  " + in.revertCommand()}
	if image {
		lines = append(lines,
			"Or by hand. Only if "+service+" still runs "+a.NewImage+":",
			fmt.Sprintf("%s -n %s set image deployment/%s %s=%s", k, shopNamespace, service, service, a.OldImage),
			fmt.Sprintf("%s -n %s rollout status deployment/%s --timeout=%s", k, shopNamespace, service, in.limits.rollout),
			"And in any case:")
	} else {
		lines = append(lines, "Or by hand:")
	}
	return strings.Join(append(lines,
		fmt.Sprintf("%s -n %s delete configmap %s --ignore-not-found", k, snowNamespace, configMapName),
		"After doing it by hand, run the revert once more, so that the injector knows."), "\n")
}

func (in *Injector) revertCommand() string {
	return "go run ./cmd/injector -kubeconfig " + quote(in.kubectl.kubeconfig) + " -dir " + quote(in.dir) + " revert"
}

// quote makes s one word for a shell.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
