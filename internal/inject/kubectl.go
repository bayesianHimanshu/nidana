package inject

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// kubectl runs the kubectl program on one cluster.
type kubectl struct {
	program    string // such as "kubectl"; tests use a stand-in
	kubeconfig string // always given, so KUBECONFIG in the shell has no effect
}

// read runs a kubectl command that changes nothing, and returns what it prints.
// It stops after limit, or when ctx is cancelled.
func (k kubectl) read(ctx context.Context, limit time.Duration, args ...string) ([]byte, error) {
	return k.run(ctx, limit, nil, args)
}

// change runs a kubectl command that changes the cluster. It goes on if ctx is
// cancelled: a command that is stopped halfway may or may not have worked. It
// still stops after limit.
func (k kubectl) change(ctx context.Context, limit time.Duration, stdin []byte, args ...string) error {
	_, err := k.run(context.WithoutCancel(ctx), limit, stdin, args)
	return err
}

func (k kubectl) run(ctx context.Context, limit time.Duration, stdin []byte, args []string) ([]byte, error) {
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	cmd := exec.CommandContext(limited, k.program, append([]string{"--kubeconfig", k.kubeconfig}, args...)...)
	// Ctrl+C in a terminal goes to every program in the foreground group. In a
	// group of its own, kubectl does not get it, and we decide when it stops.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// If kubectl started a program of its own, that one can keep the output open
	// after kubectl is killed. Do not wait for it any longer than this.
	cmd.WaitDelay = time.Second
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), nil
	}
	what := "kubectl " + strings.Join(args, " ")
	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("%s: %w", what, ctx.Err())
	case limited.Err() != nil:
		return nil, fmt.Errorf("%s: no answer within %s", what, limit)
	}
	return nil, fmt.Errorf("%s: %w: %s", what, err, strings.TrimSpace(stderr.String()))
}

// errInterrupted says that someone stopped us, such as with Ctrl+C.
var errInterrupted = errors.New("interrupted")

// interrupted returns errInterrupted if ctx was cancelled.
func interrupted(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return errInterrupted
	}
	return ctx.Err()
}
