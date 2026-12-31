// Command nidana is the command line tool. "investigate" asks the collectors
// about a service, prints a short brief and saves everything they said. "explain"
// asks Claude for the likely cause behind a saved run, and checks the answer.
//
// Usage:
//
//	nidana investigate [flags] <service>
//	nidana explain [flags] <run folder>
//
// It exits with 0 if at least one collector answered, or if there is an answer,
// even "not clear". It exits with 1 if it failed and 2 if the command line was
// wrong.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/ask"
	"github.com/bayesianHimanshu/nidana/internal/brief"
	"github.com/bayesianHimanshu/nidana/internal/collect"
	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/llm"
)

// The exit codes.
const (
	exitOK     = 0 // at least one collector answered, even if there are gaps; or the model did
	exitFailed = 1 // none answered, the service is unknown, or the run was interrupted or not saved
	exitUsage  = 2 // the command line was wrong
)

// maxRun is the most a whole run may take.
const maxRun = 3 * time.Minute

func main() {
	// ctx is cancelled on Ctrl+C (SIGINT) or SIGTERM.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// After the first signal, go back to the default behaviour, so that a
	// second Ctrl+C ends the program at once.
	context.AfterFunc(ctx, stop)

	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, time.Now)
	stop()
	os.Exit(code)
}

// run is the whole program, apart from the things only main can do. It
// returns the exit code. The brief goes to stdout and problems to stderr.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, now func() time.Time) int {
	// Nothing useful can be done if stderr itself cannot be written to.
	complain := func(format string, a ...any) { _, _ = fmt.Fprintf(stderr, "nidana: "+format+"\n", a...) }

	if len(args) > 0 && args[0] == "explain" {
		return explainRun(ctx, args[1:], llm.Endpoint, os.Getenv(ask.KeyVariable), stdout, stderr, now)
	}

	started := now().UTC()
	opts, err := parseArgs(args, stdout, started)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK // parseArgs has printed the help
	}
	if err != nil {
		complain("%v\n%s\nFor the flags: nidana investigate -h", err, usageLine)
		return exitUsage
	}

	collectCtx, cancel := context.WithTimeout(ctx, maxRun)
	defer cancel()
	result, collectErr := collect.All(collectCtx, opts.clients, opts.request)

	var store evidence.Store
	for _, e := range result.Evidence {
		store.Add(e)
	}
	record := evidence.Run{
		Service:        opts.request.Service,
		Since:          opts.request.Since,
		Until:          opts.request.Until,
		Started:        started,
		Finished:       now().UTC(),
		Gaps:           result.Gaps,
		ServiceUnknown: errors.Is(collectErr, collect.ErrUnknownService),
		// ctx, not collectCtx: running out of time is not an interruption. If
		// every collector had already answered, nothing was cut short.
		Interrupted: ctx.Err() != nil && len(result.Gaps) > 0,
	}
	for _, c := range opts.clients {
		record.Collectors = append(record.Collectors, c.Name())
	}

	// Save even a failed run: what could not be checked is worth keeping too.
	// If saving fails, still print the brief.
	path, saveErr := evidence.Save(opts.out, record, &store)
	briefErr := brief.Write(stdout, record, store.All(), path)

	code := exitOK
	fail := func(format string, a ...any) {
		complain(format, a...)
		code = exitFailed
	}
	if saveErr != nil {
		fail("%v", saveErr)
	}
	if briefErr != nil {
		fail("printing the brief: %v", briefErr)
	}
	switch {
	case record.Interrupted:
		fail("interrupted")
	case record.ServiceUnknown:
		fail("unknown service %q", record.Service)
	case result.Answered == 0:
		fail("no collector answered")
	}
	return code
}
