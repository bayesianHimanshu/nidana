// Command injector plants a fault in the made-up shop, and restores the shop
// afterwards. It runs on your own machine and uses kubectl.
//
// Usage:
//
//	injector [-kubeconfig <file>] [-dir <folder>] <command>
//
//	list            show the faults
//	plant <fault>   release a fault, after "make fault-image"
//	status          show what is planted
//	revert          put everything back; safe to run twice
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/bayesianHimanshu/nidana/internal/inject"
)

const usage = `usage: injector [-kubeconfig <file>] [-dir <folder>] <command>

  list            show the faults
  plant <fault>   release a fault, after "make fault-image"
  status          show what is planted
  revert          put everything back; safe to run twice

`

func main() {
	// Ctrl+C, a request to stop, and a terminal that is closed. Until stop is
	// called, more of them are ignored, so an undo is not cut off.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	err := run(ctx, os.Args[1:])
	stop()
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "injector:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("injector", flag.ContinueOnError)
	flags.Usage = func() {
		_, _ = fmt.Fprint(flags.Output(), usage)
		flags.PrintDefaults()
	}
	// The same default as KUBECONFIG_FILE in the Makefile.
	kubeconfig := flags.String("kubeconfig", filepath.Join(home, ".kube", "nidana.conf"), "the cluster to use; KUBECONFIG has no effect")
	dir := flags.String("dir", filepath.Join(home, ".nidana-truth"), "folder for the true causes; keep it away from the agent")
	if err := flags.Parse(args); err != nil {
		return err
	}
	// Full paths, so that a later revert works from any folder.
	if *kubeconfig, err = filepath.Abs(*kubeconfig); err != nil {
		return err
	}
	if *dir, err = filepath.Abs(*dir); err != nil {
		return err
	}

	in := inject.New(*kubeconfig, *dir, os.Stdout)
	command, rest := flags.Arg(0), flags.Args()
	switch {
	case command == "list" && len(rest) == 1:
		in.List()
		return nil
	case command == "plant" && len(rest) == 2:
		return in.Plant(ctx, rest[1])
	case command == "status" && len(rest) == 1:
		return in.Status(ctx)
	case command == "revert" && len(rest) == 1:
		return in.Revert(ctx)
	}
	flags.Usage()
	return errors.New("no such command, or the wrong number of arguments")
}
