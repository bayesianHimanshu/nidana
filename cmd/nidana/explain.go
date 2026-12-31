package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/ask"
	"github.com/bayesianHimanshu/nidana/internal/brief"
	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/llm"
)

const explainUsage = "Usage: nidana explain [flags] <run folder>"

// explainRun is the command "explain". args do not include its name. It returns
// the exit code.
func explainRun(ctx context.Context, args []string, endpoint, key string, stdout, stderr io.Writer, now func() time.Time) int {
	complain := func(format string, a ...any) { _, _ = fmt.Fprintf(stderr, "nidana: "+format+"\n", a...) }

	folder, model, err := parseExplainArgs(args, stdout)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		complain("%v\n%s\nFor the flags: nidana explain -h", err, explainUsage)
		return exitUsage
	}

	if key == "" {
		complain("%s is not set; see \"Ask for the likely cause\" in the README", ask.KeyVariable)
		return exitFailed
	}
	client, err := llm.NewClient(endpoint, key)
	if err != nil {
		complain("%s: %v", ask.KeyVariable, err)
		return exitFailed
	}
	run, items, err := evidence.Load(folder)
	if err != nil {
		complain("%v", err)
		return exitFailed
	}
	question, err := ask.NewQuestion(run, items)
	if err != nil {
		complain("%v", err)
		return exitFailed
	}

	call, err := question.Ask(ctx, client, model, now)
	if call.Response == nil {
		complain("asking the model: %v", err)
		return exitFailed // nothing came back, so there is nothing to save
	}

	code := exitOK
	fail := func(format string, a ...any) {
		complain(format, a...)
		code = exitFailed
	}
	// Save before printing, and print even if saving fails: the call has been
	// paid for.
	path, saveErr := evidence.AddFile(folder, "explain-"+call.Started.Format("20060102T150405Z"), call)
	var printErr error
	if call.Checked != nil {
		printErr = brief.WriteAnswer(stdout, run, items, *call.Checked)
	}
	printErr = errors.Join(printErr, brief.WriteCall(stdout, call.Response, path))

	if err != nil {
		fail("asking the model: %v", err)
	}
	if saveErr != nil {
		fail("%v", saveErr)
	}
	if printErr != nil {
		fail("printing the answer: %v", printErr)
	}
	return code
}

// parseExplainArgs reads the command line after "explain". If help is asked for,
// it prints it to help and returns flag.ErrHelp.
func parseExplainArgs(args []string, help io.Writer) (folder, model string, err error) {
	fs := flag.NewFlagSet("nidana explain", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // as in parseArgs
	fs.Usage = func() {}
	fs.StringVar(&model, "model", ask.DefaultModel, "the `model` to ask, by its name at OpenRouter")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(help)
			_, _ = fmt.Fprintf(help, "%s\n\nIt sends the run to OpenRouter and needs a key in %s.\n\nFlags:\n", explainUsage, ask.KeyVariable)
			fs.PrintDefaults()
		}
		return "", "", err
	}
	if strings.TrimSpace(model) == "" {
		return "", "", errors.New("-model must not be empty")
	}
	if fs.NArg() == 0 || fs.Arg(0) == "" {
		return "", "", errors.New("no run folder given")
	}
	if fs.NArg() > 1 {
		return "", "", fmt.Errorf("unexpected %q after the run folder; flags must come before it", fs.Arg(1))
	}
	return fs.Arg(0), model, nil
}
