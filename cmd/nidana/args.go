package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collect"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

const usageLine = "Usage: nidana investigate [flags] <service>"

// otherCommand is added to the usage line if it is not clear which command is
// meant.
const otherCommand = "The other command: nidana explain [flags] <run folder>"

// defaultCollectors are the collectors as "make dev" starts them.
var defaultCollectors = []string{
	"changes=http://127.0.0.1:8081",
	"owners=http://127.0.0.1:8082",
	"metrics=http://127.0.0.1:8083",
	"logs=http://127.0.0.1:8084",
}

// options is what the command line asks for.
type options struct {
	request collect.Request
	clients []*collect.Client // in the order they were given
	out     string
}

// parseArgs reads the command line, without the program's name. If help is
// asked for, it prints it to help and returns flag.ErrHelp.
func parseArgs(args []string, help io.Writer, now time.Time) (options, error) {
	if len(args) == 0 {
		return options{}, fmt.Errorf("no command given\n%s", otherCommand)
	}
	switch args[0] {
	case "investigate":
	case "-h", "-help", "--help", "help":
		_, _ = fmt.Fprintf(help, "%s\n", otherCommand)
		args = []string{"investigate", "-h"}
	default:
		return options{}, fmt.Errorf("unknown command %q\n%s", args[0], otherCommand)
	}

	fs := flag.NewFlagSet("nidana investigate", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // run prints the errors, so that they all look the same
	fs.Usage = func() {}     // and we print the help below

	window := fs.Duration("window", 24*time.Hour, "how far back to look, such as 30m or 168h")
	untilText := fs.String("until", "", "end of the time window, as an RFC 3339 `time` (default now)")
	out := fs.String("out", "runs", "`folder` to save runs in")
	var collectors []string
	fs.Func("collector", "a collector to ask, as `name=url`; repeat it for more than one.\nUsing it replaces the defaults:\n"+
		strings.Join(defaultCollectors, "\n"), func(value string) error {
		collectors = append(collectors, value)
		return nil
	})

	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(help)
			_, _ = fmt.Fprintf(help, "%s\n\nFlags:\n", usageLine)
			fs.PrintDefaults()
		}
		return options{}, err
	}

	if fs.NArg() == 0 {
		return options{}, errors.New("no service given")
	}
	// Parse stops at the service name, so a flag after it ends up here. If we
	// ignored it, the user would get an answer to a different question.
	if fs.NArg() > 1 {
		return options{}, fmt.Errorf("unexpected %q after the service name; flags must come before it", fs.Arg(1))
	}
	service := fs.Arg(0)
	if err := incident.CheckServiceName(service); err != nil {
		return options{}, err
	}
	if *window < time.Second {
		return options{}, fmt.Errorf("-window must be at least 1s, not %s", *window)
	}
	if *out == "" {
		return options{}, errors.New("-out must not be empty")
	}

	until := now
	if *untilText != "" {
		var err error
		if until, err = time.Parse(time.RFC3339, *untilText); err != nil {
			return options{}, fmt.Errorf("-until must be an RFC 3339 time such as 2026-12-17T00:00:00Z, not %q", *untilText)
		}
	}
	// Whole seconds are all the collectors are asked for, so save the same.
	until = until.UTC().Truncate(time.Second)

	if len(collectors) == 0 {
		collectors = defaultCollectors
	}
	clients, err := newClients(collectors)
	if err != nil {
		return options{}, err
	}
	return options{
		request: collect.Request{Service: service, Since: until.Add(-*window).Truncate(time.Second), Until: until},
		clients: clients,
		out:     *out,
	}, nil
}

// newClients turns "name=url" values into clients.
func newClients(values []string) ([]*collect.Client, error) {
	var clients []*collect.Client
	seen := map[string]bool{}
	for _, value := range values {
		name, url, ok := strings.Cut(value, "=")
		if !ok {
			return nil, fmt.Errorf("-collector %q must look like name=url", value)
		}
		if seen[name] {
			return nil, fmt.Errorf("-collector %s is given more than once", name)
		}
		seen[name] = true
		c, err := collect.NewClient(name, url)
		if err != nil {
			return nil, err
		}
		clients = append(clients, c)
	}
	return clients, nil
}
