package incident

import (
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode"
)

// The values a log fact can have. There is one fact about the log of every
// container, and after it one for each message in that log.
const (
	LogRead    = "read"     // we read the log of a container
	LogNotRead = "not read" // we could not, and NotRead says why
	LogNoPod   = "no pod"   // the service has no pod now
	LogMessage = "message"  // one message, and how often it was there
)

// NotRead says why we have no log of a container.
type NotRead string

// The reasons.
const (
	NotReadNotRunning   NotRead = "not_running" // the container is not running at the moment, such as before it starts
	NotReadStartedLater NotRead = "started_after_window"
	NotReadEndedEarlier NotRead = "ended_before_window"
	NotReadGone         NotRead = "gone"     // the log was deleted
	NotReadTooSlow      NotRead = "too_slow" // there was no line before we ran out of time
	NotReadTooMany      NotRead = "too_many" // there are more containers than we read
	NotReadFailed       NotRead = "failed"   // Kubernetes gave an error
)

// PeriodStart says why a covered period starts when it does.
type PeriodStart string

// PeriodEnd says why a covered period ends when it does.
type PeriodEnd string

// The reasons. Only with StartContainer is it certain that this container wrote
// nothing before.
const (
	StartAsked     PeriodStart = "asked"       // we did not ask for older lines
	StartContainer PeriodStart = "container"   // the container started then
	StartOldest    PeriodStart = "oldest_line" // Kubernetes may have deleted older lines

	EndAsked     PeriodEnd = "asked"     // the end of the window
	EndContainer PeriodEnd = "container" // the container stopped then
	EndCutOff    PeriodEnd = "cut_off"   // there was more, but we stopped reading
)

// Period is the time that a log covers. About any other time it says nothing.
type Period struct {
	From  time.Time   `json:"from"`
	To    time.Time   `json:"to"`
	Start PeriodStart `json:"start"`
	End   PeriodEnd   `json:"end"`
}

// The levels of a message. Programs can have others, and those become LevelOther.
const (
	LevelError = "error"
	LevelWarn  = "warn"
	LevelInfo  = "info"
	LevelDebug = "debug"
	LevelOther = "other"
	LevelText  = "text" // the line was not JSON, such as the first line of a Go panic
)

// LogLines says how many lines there were. Every line is in exactly one of them.
type LogLines struct {
	Error int `json:"error"`
	Warn  int `json:"warn"`
	Info  int `json:"info"`
	Debug int `json:"debug"`
	Other int `json:"other"`
	Text  int `json:"text"`
	// Unreadable lines are broken JSON or far too long. We do not show them,
	// because we cannot tell what is in them.
	Unreadable int `json:"unreadable"`
}

// Log is what a log fact says beyond the fields that every fact has.
type Log struct {
	// Previous is true for the container that ran in the same pod before the
	// present one. Kubernetes keeps the log of only one of those.
	Previous bool `json:"previous"`

	NotRead NotRead `json:"not_read,omitempty"` // only with LogNotRead
	// Waiting is the word that Kubernetes has for why a container is not running,
	// such as ContainerCreating. It can be empty.
	Waiting string `json:"waiting,omitempty"`

	// Covers is set for a log that was read, and repeated for each message in it,
	// so that nobody takes a message for more than it is.
	Covers *Period `json:"covers,omitempty"`

	// Lines has all lines of a log that was read, and LeftOut those of them whose
	// message has no fact, because there were too many.
	Lines   *LogLines `json:"lines,omitempty"`
	LeftOut *LogLines `json:"left_out,omitempty"`

	Message *LogGroup `json:"message,omitempty"` // only with LogMessage
}

// LogGroup is all lines of one log that say the same. IDs in them were replaced,
// and long texts were cut. Any program can write anything here.
type LogGroup struct {
	Level string `json:"level"`
	Text  string `json:"text"`
	Error string `json:"error"` // empty if the line had none
	Count int    `json:"count"`
}

// MaxLogText is the most bytes a text in a LogGroup has as JSON, where some
// characters take 6.
const MaxLogText = 300

// closeToStart is how soon after the start of a period a message counts as close
// to it.
const closeToStart = 5 * time.Minute

// MayBeOlder reports whether the first time of a message is close to the start of a
// period before which the container may have written it too. Then the first time
// says little about when it began.
func (f Fact) MayBeOlder() bool {
	return f.Kind == FactLog && f.Value == LogMessage &&
		f.Log.Covers.Start != StartContainer && f.Time.Sub(f.Log.Covers.From) <= closeToStart
}

func (f Fact) checkLog() error {
	l := f.Log
	if (f.Subject == "") != (f.Value == LogNoPod) {
		return fmt.Errorf("the log fact %q has the pod %q", f.Value, f.Subject)
	}
	if f.Time.IsZero() {
		return errors.New("a log fact without a time")
	}
	hasLines := f.Value == LogRead || f.Value == LogMessage
	if (l.Covers != nil) != hasLines || (f.End != nil) != hasLines {
		return fmt.Errorf("a log fact %q must say which time it covers only if the log was read", f.Value)
	}
	if (l.Lines != nil) != (f.Value == LogRead) || (l.LeftOut != nil && l.Lines == nil) {
		return fmt.Errorf("a log fact %q must count all lines only if it is about a whole log", f.Value)
	}
	if (l.Message != nil) != (f.Value == LogMessage) {
		return fmt.Errorf("a log fact %q must have a message only if it is about one", f.Value)
	}
	if (l.NotRead != "") != (f.Value == LogNotRead) || (l.Waiting != "" && l.NotRead != NotReadNotRunning) {
		return fmt.Errorf("a log fact %q with the reason %q", f.Value, l.NotRead)
	}
	if l.Covers != nil {
		if err := l.Covers.check(); err != nil {
			return err
		}
	}

	switch f.Value {
	case LogNoPod:
		return nil
	case LogNotRead:
		switch l.NotRead {
		case NotReadNotRunning, NotReadStartedLater, NotReadEndedEarlier, NotReadGone, NotReadTooSlow, NotReadTooMany, NotReadFailed:
			return nil
		}
		return fmt.Errorf("unknown reason %q for a log that was not read", l.NotRead)
	case LogRead:
		if !f.Time.Equal(l.Covers.From) || !f.End.Equal(l.Covers.To) {
			return errors.New("the times of a log are not those that it covers")
		}
		if !l.Lines.covers(l.LeftOut) {
			return errors.New("a log has fewer than 0 lines, or fewer than were left out")
		}
		return nil
	case LogMessage:
		if f.Time.Before(l.Covers.From) || f.End.Before(f.Time) || f.End.After(l.Covers.To) {
			return errors.New("a message is outside of the time that its log covers")
		}
		return l.Message.check()
	}
	return fmt.Errorf("unknown value %q for a log fact", f.Value)
}

func (p Period) check() error {
	if p.From.IsZero() || p.To.Before(p.From) {
		return errors.New("a log covers a time that ends before it starts")
	}
	if !slices.Contains([]PeriodStart{StartAsked, StartContainer, StartOldest}, p.Start) ||
		!slices.Contains([]PeriodEnd{EndAsked, EndContainer, EndCutOff}, p.End) {
		return fmt.Errorf("a log covers a time with the start %q and the end %q", p.Start, p.End)
	}
	return nil
}

// Add adds n lines with a level to the right number.
func (l *LogLines) Add(level string, n int) {
	switch level {
	case LevelError:
		l.Error += n
	case LevelWarn:
		l.Warn += n
	case LevelInfo:
		l.Info += n
	case LevelDebug:
		l.Debug += n
	case LevelText:
		l.Text += n
	default:
		l.Other += n
	}
}

// covers reports whether there are at least as many lines of each kind as in part,
// which can be nil, and none of the numbers is below 0.
func (l LogLines) covers(part *LogLines) bool {
	if part == nil {
		part = &LogLines{}
	}
	all, some := l.list(), part.list()
	for i := range all {
		if some[i] < 0 || all[i] < some[i] {
			return false
		}
	}
	return true
}

func (l LogLines) list() []int {
	return []int{l.Error, l.Warn, l.Info, l.Debug, l.Other, l.Text, l.Unreadable}
}

func (g LogGroup) check() error {
	if !slices.Contains([]string{LevelError, LevelWarn, LevelInfo, LevelDebug, LevelOther, LevelText}, g.Level) {
		return fmt.Errorf("unknown level %q", g.Level)
	}
	if g.Count < 1 {
		return fmt.Errorf("a message that was there %d times", g.Count)
	}
	for _, text := range []string{g.Text, g.Error} {
		if len(text) > MaxLogText {
			return fmt.Errorf("a text of a log has %d bytes; the most is %d", len(text), MaxLogText)
		}
		for _, r := range text {
			if !unicode.IsPrint(r) {
				return errors.New("a text of a log has characters that cannot be printed")
			}
		}
	}
	return nil
}
