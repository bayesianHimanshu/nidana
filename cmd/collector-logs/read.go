package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/kube"
)

const (
	// maxLog is the most we read of one log, in bytes. Kubernetes starts a new file
	// at 10 MiB, unless the cluster has another limit, and only gives us the newest.
	maxLog = 12 << 20
	// maxLine is the longest line we look into, with its time.
	maxLine = 64 << 10
	// quickStart is how soon after its start a container writes its first line. If
	// the oldest line is later, there may have been older ones that are gone.
	quickStart = time.Minute
)

// contents is what we read of one log.
type contents struct {
	covers  incident.Period
	oldest  time.Time // of the oldest line that Kubernetes still has; zero if it has none
	counted counter
}

// read reads the log of c from since to until, and keeps what it found, or why there
// is nothing, in c. It returns an error if we may not read logs, or if nobody waits
// for the answer any more.
func (l *logs) read(ctx context.Context, c *container, since, until time.Time) error {
	fail := func(err error) error {
		c.log = nil
		var status *kube.StatusError
		switch {
		case errors.As(err, &status) && (status.Code == http.StatusUnauthorized || status.Code == http.StatusForbidden):
			return err
		case errors.Is(ctx.Err(), context.Canceled):
			return err
		case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
			c.notRead = incident.NotReadTooSlow
		case errors.As(err, &status) && status.Code == http.StatusNotFound,
			errors.As(err, &status) && status.Code == http.StatusBadRequest && c.request.Previous:
			c.notRead = incident.NotReadGone
		case errors.As(err, &status) && status.Code == http.StatusBadRequest:
			c.notRead = incident.NotReadNotRunning // it was running when we got the list
		default:
			c.notRead = incident.NotReadFailed
		}
		return nil
	}

	oldest, err := l.oldestLine(ctx, c.request)
	if err != nil {
		return fail(err)
	}
	body, err := l.kube.Log(ctx, c.request)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = body.Close() }() // we only read, so a failed close loses nothing

	c.log = &contents{oldest: oldest}
	first, last, problem := c.log.counted.countAll(body, since, until)
	cutOff := problem != nil
	if first.IsZero() && cutOff {
		if errors.Is(problem, errTooBig) {
			problem = errors.New("no line has a time")
		}
		return fail(problem)
	}
	covers, isCovered := period(since, until, c.ran, oldest, first, last, cutOff)
	if !isCovered {
		c.log, c.notRead = nil, incident.NotReadGone
		return nil
	}
	c.log.covers = covers
	return nil
}

// oldestLine returns the time of the oldest line that Kubernetes still has, or the
// zero time if it has none. It deletes old lines without saying so, and this is the
// only way to notice.
func (l *logs) oldestLine(ctx context.Context, r kube.LogRequest) (time.Time, error) {
	r.Since, r.Limit = time.Time{}, 64 // enough for the time of one line
	body, err := l.kube.Log(ctx, r)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = body.Close() }()
	start, err := io.ReadAll(io.LimitReader(body, 64))
	if err != nil || len(start) == 0 {
		return time.Time{}, err
	}
	at, _, ok := splitTime(start)
	if !ok {
		// A node that cannot read the file says so in place of the log.
		return time.Time{}, errors.New("the log does not start with a time")
	}
	return at, nil
}

// period works out which time a log covers. first and last are the times of the first
// and the last line that we read, zero if there was none. It returns false if all that
// is left of the log is from after the window.
func period(since, until time.Time, ran kube.Ran, oldest, first, last time.Time, cutOff bool) (incident.Period, bool) {
	p := incident.Period{From: since, To: until, Start: incident.StartAsked, End: incident.EndAsked}
	if ran.Started.After(since) {
		p.From, p.Start = ran.Started.UTC(), incident.StartContainer
	}
	if oldest.After(p.From) && oldest.Sub(ran.Started) > quickStart {
		if oldest.After(until) {
			return p, false
		}
		p.From, p.Start = oldest, incident.StartOldest
	}

	// Kubernetes rounds the end down to a whole second.
	if end := ran.Finished.Add(time.Second); !ran.Finished.IsZero() && end.Before(until) {
		p.To, p.End = end.UTC(), incident.EndContainer
	}
	if cutOff {
		p.To, p.End = last, incident.EndCutOff
	}
	// The times of lines and of containers come from different programs on the node.
	if !first.IsZero() && first.Before(p.From) {
		p.From = first
	}
	if last.After(p.To) {
		p.To = last
	}
	return p, true
}

var errTooBig = errors.New("the log is too big")

// countAll reads a log line by line and counts what is in it from since to until. It
// returns the times of the first and the last of those lines, and an error if it had
// to stop before the end. What it counted until then is still right.
func (c *counter) countAll(log io.Reader, since, until time.Time) (first, last time.Time, err error) {
	limited := &io.LimitedReader{R: log, N: maxLog}
	lines := bufio.NewReaderSize(limited, maxLine)
	untimed := 0
	for {
		line, err := lines.ReadSlice('\n')
		isLong := errors.Is(err, bufio.ErrBufferFull)
		at, text, hasTime := splitTime(line)
		for errors.Is(err, bufio.ErrBufferFull) { // skip the rest of it
			_, err = lines.ReadSlice('\n')
		}
		// If we stop early, the last line is not whole.
		if err != nil && !errors.Is(err, io.EOF) {
			return first, last, err
		}
		if err != nil && limited.N == 0 {
			return first, last, errTooBig
		}

		switch {
		case len(line) == 0:
		case !hasTime:
			// The rest of a long line whose start is older than since.
			untimed++
		case at.Before(since):
		case at.After(until):
			// Kubernetes cannot be asked to stop here. All that follow are later.
			return first, last, nil
		default:
			if first.IsZero() {
				first = at
			}
			last = at
			if isLong {
				c.lines.Unreadable++
			} else {
				c.add(at, text)
			}
		}
		if err != nil { // the end
			if first.IsZero() && untimed > 0 {
				return first, last, errors.New("no line has a time")
			}
			c.lines.Unreadable += untimed
			return first, last, nil
		}
	}
}

// splitTime splits a line into the time that Kubernetes puts before it, and the rest.
func splitTime(line []byte) (time.Time, []byte, bool) {
	stamp, text, _ := bytes.Cut(line, []byte(" "))
	at, err := time.Parse(time.RFC3339Nano, string(stamp))
	return at.UTC(), text, err == nil
}
