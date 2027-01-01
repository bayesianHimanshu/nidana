package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/kube"
)

const (
	// totalTimeout is for everything together. internal/collect waits 10 seconds for
	// us, so our own answer still arrives.
	totalTimeout = 8 * time.Second
	// lookBack is how far before the end of the window we read.
	lookBack = time.Hour

	maxContainers = 20 // the most logs we read
	atOnce        = 4  // how many of them at the same time
	// The most messages with a fact: in one log, and in all logs together. The
	// prompt has to have room for them.
	maxMessages    = 40
	maxAllMessages = 80
)

// logs reports what the pods of a service wrote. It implements
// collector.Collector.
type logs struct {
	kube    *kube.Client
	timeout time.Duration    // totalTimeout; tests use less
	now     func() time.Time // the clock; tests replace it
}

func (l *logs) Name() string { return "logs" }

// Collect reads the logs of the pods that req.Service has now, for at most the last
// hour before req.Until.
//
// That a service has no pod is a fact here and not ErrUnknownService, because
// Kubernetes cannot tell the two apart.
func (l *logs) Collect(ctx context.Context, req collector.Request) ([]incident.Evidence, error) {
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	// Whole seconds, because that is what we can ask Kubernetes for.
	until := req.Until.UTC().Truncate(time.Second)
	since := req.Since.UTC().Truncate(time.Second)
	if earliest := until.Add(-lookBack); since.Before(earliest) {
		since = earliest
	}

	pods, err := l.kube.Pods(ctx, req.Service)
	if err != nil {
		return nil, err
	}
	r := &report{service: req.Service, looked: l.now().UTC()}
	if len(pods) == 0 {
		err := r.add(incident.Fact{Value: incident.LogNoPod, Time: r.looked, Log: &incident.Log{}},
			"GET "+l.kube.PodsPath(req.Service), map[string]int{"pods": 0})
		return r.evidence, err
	}

	slices.SortFunc(pods, func(a, b kube.Pod) int { return cmp.Compare(a.Metadata.Name, b.Metadata.Name) })
	var found []*container
	for _, p := range pods {
		found = append(found, containersOf(p, req.Service, since, until)...)
	}
	if err := l.readAll(ctx, found, since, until); err != nil {
		return nil, err
	}

	share := min(maxMessages, maxAllMessages/min(len(found), maxContainers))
	for _, c := range found {
		if err := r.addContainer(c, share, l.kube); err != nil {
			return nil, err
		}
	}
	return r.evidence, nil
}

// container is one container, and what we read of its log.
type container struct {
	request  kube.LogRequest
	ran      kube.Ran
	restarts int // of the pod's container, until now

	notRead incident.NotRead // empty if there is a log to read, or if it was read
	waiting string
	log     *contents
}

// containersOf returns the containers of a pod that can have something about the
// time from since to until: the present one, and before it the previous one if that
// was still running then.
//
// The list of pods is about now. So this can also be a pod that did not exist yet.
func containersOf(p kube.Pod, service string, since, until time.Time) []*container {
	// Each of the shop's pods has one container of ours, with the service's name. A
	// database has another name, and its log is not ours to read.
	one := func() *container {
		return &container{request: kube.LogRequest{Pod: p.Metadata.Name, Container: service, Since: since}}
	}
	now := one()
	if p.Metadata.Created.After(until) {
		now.notRead = incident.NotReadStartedLater
		return []*container{now}
	}
	status, known := p.Container(service)
	if !known {
		now.notRead = incident.NotReadNotRunning
		return []*container{now}
	}
	now.restarts = status.Restarts

	var out []*container
	if last := status.Last.Terminated; last != nil && !last.Started.IsZero() && !last.Finished.Before(since) && !last.Started.After(until) {
		previous := one()
		previous.request.Previous, previous.ran, previous.restarts = true, *last, status.Restarts
		out = append(out, previous)
	}

	switch {
	case status.State.Running != nil:
		now.ran = *status.State.Running
	case status.State.Terminated != nil:
		now.ran = *status.State.Terminated
	case status.State.Waiting != nil:
		now.waiting = oneWord(status.State.Waiting.Reason)
	}
	switch {
	case now.ran.Started.IsZero():
		now.notRead = incident.NotReadNotRunning
	case now.ran.Started.After(until):
		now.notRead = incident.NotReadStartedLater
	case !now.ran.Finished.IsZero() && now.ran.Finished.Before(since):
		now.notRead = incident.NotReadEndedEarlier
	}
	return append(out, now)
}

// oneWord returns s if it is a word such as ContainerCreating, and otherwise "".
func oneWord(s string) string {
	isLetter := func(r rune) bool { return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') }
	if len(s) > 40 || strings.ContainsFunc(s, func(r rune) bool { return !isLetter(r) }) {
		return ""
	}
	return s
}

// readAll reads the logs of all containers, a few at a time. A log that cannot be
// read does not stop the others. It returns an error only if Kubernetes does not let
// us read at all.
func (l *logs) readAll(ctx context.Context, all []*container, since, until time.Time) error {
	// The first error given to stop is kept as the cause, and stops the others.
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)

	running := make(chan struct{}, atOnce) // one value for each log being read
	var wg sync.WaitGroup
	reading := 0
	for _, c := range all {
		if c.notRead != "" {
			continue
		}
		if reading == maxContainers {
			c.notRead = incident.NotReadTooMany
			continue
		}
		reading++
		// Each goroutine changes only its own container, so no lock is needed.
		wg.Go(func() {
			running <- struct{}{}
			defer func() { <-running }()
			if err := l.read(ctx, c, since, until); err != nil {
				stop(err)
			}
		})
	}
	wg.Wait()
	// Running out of time is not an error here: each container says so itself.
	if err := context.Cause(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

// report collects the evidence for one request.
type report struct {
	service  string
	looked   time.Time // when Kubernetes gave us the list of pods
	evidence []incident.Evidence
}

// add adds one fact. raw is what we keep of the source's answer.
func (r *report) add(f incident.Fact, asked string, raw any) error {
	f.Kind, f.ServiceID = incident.FactLog, r.service
	// Never send what internal/collect would refuse: this error says more.
	if err := f.Check(); err != nil {
		return fmt.Errorf("working out the answer: %w", err)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return fmt.Errorf("writing down the answer: %w", err)
	}
	r.evidence = append(r.evidence, incident.Evidence{
		Collector: "logs", Query: asked, Observed: r.looked, Fact: f, Raw: encoded,
	})
	return nil
}

// addContainer adds the fact about a log, and one for each of its messages, at most
// share of them.
func (r *report) addContainer(c *container, share int, client *kube.Client) error {
	pod, previous := c.request.Pod, c.request.Previous
	if c.notRead != "" {
		return r.add(incident.Fact{
			Subject: pod, Value: incident.LogNotRead, Time: r.looked,
			Log: &incident.Log{Previous: previous, NotRead: c.notRead, Waiting: c.waiting},
		}, "GET "+client.PodsPath(r.service), map[string]any{"restarts": c.restarts, "waiting": c.waiting})
	}

	asked := "GET " + client.LogPath(c.request)
	covers := c.log.covers
	groups, leftOut := c.log.counted.pick(share)
	about := &incident.Log{Previous: previous, Covers: &covers, Lines: &c.log.counted.lines}
	if leftOut != (incident.LogLines{}) {
		about.LeftOut = &leftOut
	}
	err := r.add(incident.Fact{Subject: pod, Value: incident.LogRead, Time: covers.From, End: &covers.To, Log: about}, asked,
		map[string]any{"restarts": c.restarts, "started": c.ran.Started, "oldest_line": c.log.oldest, "lines": c.log.counted.lines})
	if err != nil {
		return err
	}
	for _, g := range groups {
		message := incident.LogGroup{Level: g.level, Text: g.text, Error: g.err, Count: g.count}
		err := r.add(incident.Fact{
			Subject: pod, Value: incident.LogMessage, Time: g.first, End: &g.last,
			Log: &incident.Log{Previous: previous, Covers: &covers, Message: &message},
		}, asked, map[string]any{"message": message, "first": g.first, "last": g.last})
		if err != nil {
			return err
		}
	}
	return nil
}
