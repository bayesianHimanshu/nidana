package brief

import (
	"fmt"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// writeLogs prints what the pods wrote to their logs. It only repeats it: whether a
// message matters is not decided here.
func writeLogs(b *strings.Builder, run evidence.Run, items []incident.Evidence) {
	facts := ofKind(items, incident.FactLog)
	if len(facts) == 0 {
		b.WriteString("\nLogs\n")
		fmt.Fprintf(b, "  %s\n", whyNone(run, logsCollector, "the logs", "the collector said nothing about them"))
		return
	}
	b.WriteString("\nLogs: the messages of each pod, in alphabetical order, times in UTC\n")
	for _, e := range facts {
		f := e.Fact
		switch f.Value {
		case incident.LogNoPod:
			fmt.Fprintf(b, "  [%s] no pod %s\n", e.ID, whenLooked(run, f))
		case incident.LogNotRead:
			fmt.Fprintf(b, "  [%s] %s: %s\n", e.ID, containerText(f), notReadText(run, f))
		case incident.LogRead:
			writeLog(b, e, f.Time.UTC().Format(time.DateOnly) != run.Until.UTC().Format(time.DateOnly))
		case incident.LogMessage:
			writeMessage(b, e)
		}
	}
}

// whenLooked says at which moment something was so. The list of pods is always about
// the moment we looked, and not about the end of the window.
func whenLooked(run evidence.Run, f incident.Fact) string {
	s := "at " + clock(f.Time) + ", when we looked"
	if f.Time.Sub(run.Until) > time.Minute {
		s += "; that is after the window, so this does not say if there was one then"
	}
	return s
}

func containerText(f incident.Fact) string {
	if f.Log.Previous {
		return clean(f.Subject) + ", the container before the present one"
	}
	return clean(f.Subject)
}

func notReadText(run evidence.Run, f incident.Fact) string {
	switch f.Log.NotRead {
	case incident.NotReadNotRunning:
		s := "no log, because it was not running at " + clock(f.Time) + ", when we looked"
		if f.Log.Waiting != "" {
			s += " (" + clean(f.Log.Waiting) + ")"
		}
		return s
	case incident.NotReadStartedLater:
		return "it started after " + clock(run.Until) + ", so its log does not cover the window"
	case incident.NotReadEndedEarlier:
		return "it stopped before the part of the window that we read, so its log does not cover it"
	case incident.NotReadGone:
		return "could not read its log, because Kubernetes does not have it any more"
	case incident.NotReadTooSlow:
		return "could not read its log, because it did not come in time"
	case incident.NotReadTooMany:
		return "its log was not read, because there are too many"
	case incident.NotReadFailed:
		return "could not read its log, because of an error in Kubernetes"
	}
	return clean(string(f.Log.NotRead)) // not reached: internal/collect refuses other reasons
}

// writeLog prints which time a log covers, and how many lines it has.
func writeLog(b *strings.Builder, e incident.Evidence, withDate bool) {
	c := e.Fact.Log.Covers
	from, to := seconds(c.From), seconds(c.To)
	if withDate {
		from, to = clock(c.From), clock(c.To)
	}
	fmt.Fprintf(b, "  [%s] %s: covers only %s to %s\n", e.ID, containerText(e.Fact), from, to)

	switch c.Start {
	case incident.StartContainer:
		b.WriteString("      It started then. What ran before it may have had the same messages.\n")
	case incident.StartOldest:
		b.WriteString("      There may have been older lines, which Kubernetes no longer has.\n")
	case incident.StartAsked:
		b.WriteString("      We did not read further back.\n")
	}
	switch c.End {
	case incident.EndContainer:
		b.WriteString("      It stopped then.\n")
	case incident.EndCutOff:
		b.WriteString("      CUT OFF: there are newer lines, but it was too much to read.\n")
	case incident.EndAsked:
	}
	fmt.Fprintf(b, "      Lines: %s\n", linesText(*e.Fact.Log.Lines, true))
	if left := e.Fact.Log.LeftOut; left != nil {
		fmt.Fprintf(b, "      LEFT OUT, because there are too many different messages: %s\n", linesText(*left, false))
	}
}

// linesText writes how many lines there are of each level. With zeros, it says so for
// the most common levels even if there are none.
func linesText(l incident.LogLines, zeros bool) string {
	var parts []string
	add := func(name string, n int, always bool) {
		if n > 0 || always {
			parts = append(parts, fmt.Sprintf("%d %s", n, name))
		}
	}
	add("error", l.Error, zeros)
	add("warn", l.Warn, zeros)
	add("info", l.Info, zeros)
	add("debug", l.Debug, false)
	add("of another level", l.Other, false)
	add("not JSON", l.Text, false)
	add("not readable", l.Unreadable, false)
	return strings.Join(parts, ", ")
}

func writeMessage(b *strings.Builder, e incident.Evidence) {
	f, m := e.Fact, e.Fact.Log.Message
	// %q would also write an accent or a dash as it is, but a quote as \", so that
	// nobody can make a text look as if it ended earlier.
	text := fmt.Sprintf("%q", clean(m.Text))
	if m.Error != "" {
		text += fmt.Sprintf(", error %q", clean(m.Error))
	}
	level := clean(m.Level)
	switch m.Level {
	case incident.LevelText:
		level = "not JSON"
	case incident.LevelOther:
		level = "another level"
	}
	when := fmt.Sprintf("%d times, from %s to %s", m.Count, seconds(f.Time), seconds(*f.End))
	if m.Count == 1 {
		when = "once, at " + seconds(f.Time)
	}
	if f.MayBeOlder() {
		when += "; it may have begun earlier, because we only know the log from " + seconds(f.Log.Covers.From)
	}
	fmt.Fprintf(b, "    [%s] %s: %s\n        %s\n", e.ID, level, text, when)
}

// seconds writes a time of the day. A log covers at most an hour, and its date is that
// of the end of the window, or it is written before the messages.
func seconds(t time.Time) string { return t.UTC().Format("15:04:05") }
