package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/brief"
	"github.com/bayesianHimanshu/nidana/internal/check"
	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/explain"
	"github.com/bayesianHimanshu/nidana/internal/llm"
)

const explainUsage = "Usage: nidana explain [flags] <run folder>"

const (
	defaultModel = "anthropic/claude-haiku-5.5"
	keyVariable  = "OPENROUTER_API_KEY"

	// maxTokens is the most the model may write. Its reasoning counts too, so
	// this is far more than the answer itself needs.
	maxTokens = 16_000
)

// savedAnswer is one call to the model. It is saved in the folder of the run.
type savedAnswer struct {
	Asked     string         `json:"asked"` // the model that we asked for
	MaxTokens int            `json:"max_tokens"`
	Started   time.Time      `json:"started"`
	Finished  time.Time      `json:"finished"`
	Prompt    explain.Prompt `json:"prompt"`
	Response  *llm.Response  `json:"response"` // with the raw answer, the model, the tokens and the cost
	Checked   *check.Result  `json:"checked"`  // null if there is no answer
	Error     string         `json:"error"`    // why there is no answer; empty if there is one
}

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
		complain("%s is not set; see \"Ask for the likely cause\" in the README", keyVariable)
		return exitFailed
	}
	client, err := llm.NewClient(endpoint, key)
	if err != nil {
		complain("%s: %v", keyVariable, err)
		return exitFailed
	}
	run, items, err := evidence.Load(folder)
	if err != nil {
		complain("%v", err)
		return exitFailed
	}
	prompt, err := explain.NewPrompt(run, items)
	if err != nil {
		complain("%v", err)
		return exitFailed
	}

	record := savedAnswer{Asked: model, MaxTokens: maxTokens, Started: now().UTC(), Prompt: prompt}
	resp, err := client.Ask(ctx, llm.Request{
		Model: model, System: prompt.System, User: prompt.User,
		SchemaName: "answer", Schema: explain.Schema, MaxTokens: maxTokens,
	})
	if resp == nil {
		complain("asking the model: %v", err)
		return exitFailed // nothing came back, so there is nothing to save
	}

	var answer explain.Answer
	if err == nil {
		answer, err = explain.ParseAnswer(resp.Content)
	}
	record.Finished, record.Response = now().UTC(), resp
	if err != nil {
		record.Error = err.Error()
	} else {
		result := check.Answer(answer, run, items)
		record.Checked = &result
	}

	code := exitOK
	fail := func(format string, a ...any) {
		complain(format, a...)
		code = exitFailed
	}
	// Save before printing, and print even if saving fails: the call has been
	// paid for.
	path, saveErr := evidence.AddFile(folder, "explain-"+record.Started.Format("20060102T150405Z"), record)
	var printErr error
	if record.Checked != nil {
		printErr = brief.WriteAnswer(stdout, run, items, *record.Checked)
	}
	printErr = errors.Join(printErr, brief.WriteCall(stdout, resp, path))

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
	fs.StringVar(&model, "model", defaultModel, "the `model` to ask, by its name at OpenRouter")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(help)
			_, _ = fmt.Fprintf(help, "%s\n\nIt sends the run to OpenRouter and needs a key in %s.\n\nFlags:\n", explainUsage, keyVariable)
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
