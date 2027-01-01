package incident

import (
	"strings"
	"testing"
	"time"
)

var logEnd = time.Date(2026, time.December, 24, 16, 30, 0, 0, time.UTC)

func covers(start PeriodStart) *Period {
	return &Period{From: logEnd.Add(-time.Hour), To: logEnd, Start: start, End: EndAsked}
}

func readLog() Fact {
	return Fact{Kind: FactLog, Subject: "a-1", Value: LogRead, Time: logEnd.Add(-time.Hour), End: ptr(logEnd),
		Log: &Log{Covers: covers(StartAsked), Lines: &LogLines{Warn: 3, Info: 2}, LeftOut: &LogLines{Info: 2}}}
}

func logMessage(after time.Duration, start PeriodStart) Fact {
	first := logEnd.Add(-time.Hour + after)
	return Fact{Kind: FactLog, Subject: "a-1", Value: LogMessage, Time: first, End: ptr(logEnd),
		Log: &Log{Covers: covers(start), Message: &LogGroup{Level: LevelWarn, Text: "not saved", Count: 3}}}
}

func notRead(reason NotRead) Fact {
	return Fact{Kind: FactLog, Subject: "a-1", Value: LogNotRead, Time: logEnd, Log: &Log{NotRead: reason}}
}

func noPod() Fact { return Fact{Kind: FactLog, Value: LogNoPod, Time: logEnd, Log: &Log{}} }

func TestCheckLog(t *testing.T) {
	waiting := notRead(NotReadNotRunning)
	waiting.Log.Waiting = "ContainerCreating"
	for name, f := range map[string]Fact{
		"read": readLog(), "message": logMessage(0, StartContainer), "not read": notRead(NotReadGone), "waiting": waiting, "no pod": noPod(),
	} {
		if err := f.Check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	edit := func(f Fact, change func(*Fact)) Fact { change(&f); return f }
	message := func() Fact { return logMessage(time.Minute, StartAsked) }
	for name, f := range map[string]Fact{
		"no log":                         edit(readLog(), func(f *Fact) { f.Log = nil }),
		"an owner with a log":            edit(readLog(), func(f *Fact) { f.Kind = FactOwner }),
		"an unknown value":               edit(readLog(), func(f *Fact) { f.Value = "maybe" }),
		"read, but not what it covers":   edit(readLog(), func(f *Fact) { f.Log.Covers = nil }),
		"read, with another time":        edit(readLog(), func(f *Fact) { f.Time = f.Time.Add(1) }),
		"read, without lines":            edit(readLog(), func(f *Fact) { f.Log.Lines = nil }),
		"more left out than there were":  edit(readLog(), func(f *Fact) { f.Log.LeftOut.Error = 1 }),
		"fewer than no lines":            edit(readLog(), func(f *Fact) { f.Log.Lines.Text = -1 }),
		"no reason for the start":        edit(readLog(), func(f *Fact) { f.Log.Covers.Start = "" }),
		"no reason for the end":          edit(readLog(), func(f *Fact) { f.Log.Covers.End = "" }),
		"read, with a reason":            edit(readLog(), func(f *Fact) { f.Log.NotRead = NotReadGone }),
		"read, without a pod":            edit(readLog(), func(f *Fact) { f.Subject = "" }),
		"a message without its text":     edit(message(), func(f *Fact) { f.Log.Message = nil }),
		"a message that was never there": edit(message(), func(f *Fact) { f.Log.Message.Count = 0 }),
		"a message without an end":       edit(message(), func(f *Fact) { f.End = nil }),
		"a message too early":            edit(message(), func(f *Fact) { f.Time = f.Time.Add(-time.Hour) }),
		"a message too late":             edit(message(), func(f *Fact) { f.End = ptr(logEnd.Add(1)) }),
		"the wrong way round":            edit(message(), func(f *Fact) { f.End = ptr(f.Time.Add(-1)) }),
		"an unknown level":               edit(message(), func(f *Fact) { f.Log.Message.Level = "WARN" }),
		"a long text":                    edit(message(), func(f *Fact) { f.Log.Message.Error = strings.Repeat("x", MaxLogText+1) }),
		"a text of two lines":            edit(message(), func(f *Fact) { f.Log.Message.Text = "a\nb" }),
		"not read, without a reason":     notRead(""),
		"not read, unknown reason":       notRead("luck"),
		"not read, but it covers a time": edit(notRead(NotReadGone), func(f *Fact) { f.Log.Covers = covers(StartAsked) }),
		"waiting, for another reason":    edit(notRead(NotReadGone), func(f *Fact) { f.Log.Waiting = "X" }),
		"no pod, with a name":            edit(noPod(), func(f *Fact) { f.Subject = "a-1" }),
		"no pod, without a time":         edit(noPod(), func(f *Fact) { f.Time = time.Time{} }),
	} {
		if f.Check() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestMayBeOlder(t *testing.T) {
	for _, tt := range []struct {
		fact Fact
		want bool
	}{
		{logMessage(0, StartAsked), true},
		{logMessage(closeToStart, StartOldest), true},
		{logMessage(closeToStart+1, StartAsked), false},
		{logMessage(0, StartContainer), false}, // it wrote nothing before
		{readLog(), false},
		{noPod(), false},
	} {
		if got := tt.fact.MayBeOlder(); got != tt.want {
			t.Errorf("%s from %s, %s: %v, want %v", tt.fact.Value, tt.fact.Time, tt.fact.Subject, got, tt.want)
		}
	}
}
