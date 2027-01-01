package brief

import (
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

func logFact(id, pod, value string, from, to time.Time, l incident.Log) incident.Evidence {
	f := incident.Fact{Kind: incident.FactLog, Subject: pod, Value: value, Time: from, Log: &l}
	if !to.IsZero() {
		f.End = &to
	}
	return incident.Evidence{ID: id, Fact: f}
}

func TestLogs(t *testing.T) {
	ago := func(minutes int) time.Time { return until.Add(-time.Duration(minutes) * time.Minute) }
	old := &incident.Period{From: ago(60), To: ago(20), Start: incident.StartAsked, End: incident.EndContainer}
	present := &incident.Period{From: ago(20), To: ago(5), Start: incident.StartContainer, End: incident.EndCutOff}
	message := func(level, text, err string, count int) *incident.LogGroup {
		return &incident.LogGroup{Level: level, Text: text, Error: err, Count: count}
	}
	got := write(t, testRun(), []incident.Evidence{
		logFact("E1", "checkout-1", incident.LogRead, ago(60), ago(20), incident.Log{Previous: true, Covers: old,
			Lines: &incident.LogLines{Warn: 2, Text: 4}}),
		logFact("E2", "checkout-1", incident.LogMessage, ago(58), ago(30), incident.Log{Previous: true, Covers: old, Message: message("warn", "not saved", "no \"room\"", 2)}),
		logFact("E3", "checkout-1", incident.LogMessage, ago(20), ago(20), incident.Log{Previous: true, Covers: old, Message: message("text", "panic: oh", "", 1)}),
		logFact("E4", "checkout-1", incident.LogRead, ago(20), ago(5), incident.Log{Covers: present,
			Lines: &incident.LogLines{Info: 7, Unreadable: 1}, LeftOut: &incident.LogLines{Info: 5}}),
		logFact("E5", "checkout-1", incident.LogMessage, ago(20), ago(6), incident.Log{Covers: present, Message: message("info", "ready\x1b[2J", "", 2)}),
		logFact("E6", "checkout-2", incident.LogNotRead, until.Add(time.Second), time.Time{}, incident.Log{NotRead: incident.NotReadNotRunning, Waiting: "ContainerCreating"}),
		logFact("E7", "checkout-3", incident.LogNotRead, until.Add(time.Second), time.Time{}, incident.Log{NotRead: incident.NotReadStartedLater}),
	}, "runs/x")
	want := `
Logs: the messages of each pod, in alphabetical order, times in UTC
  [E1] checkout-1, the container before the present one: covers only 15:30:00 to 16:10:00
      We did not read further back.
      It stopped then.
      Lines: 0 error, 2 warn, 0 info, 4 not JSON
    [E2] warn: "not saved", error "no \"room\""
        2 times, from 15:32:00 to 16:00:00; it may have begun earlier, because we only know the log from 15:30:00
    [E3] not JSON: "panic: oh"
        once, at 16:10:00
  [E4] checkout-1: covers only 16:10:00 to 16:25:00
      It started then. What ran before it may have had the same messages.
      CUT OFF: there are newer lines, but it was too much to read.
      Lines: 0 error, 0 warn, 7 info, 1 not readable
      LEFT OUT, because there are too many different messages: 5 info
    [E5] info: "ready [2J"
        2 times, from 16:10:00 to 16:24:00
  [E6] checkout-2: no log, because it was not running at 2026-12-24 16:30:01, when we looked (ContainerCreating)
  [E7] checkout-3: it started after 2026-12-24 16:30:00, so its log does not cover the window

Changes`
	if !strings.Contains(got, want) {
		t.Errorf("brief is:\n%s\nwant in it:\n%s", got, want)
	}
}

// "No pod" is about the moment we looked. If the window is long over, that must be
// clear.
func TestNoPod(t *testing.T) {
	for _, tt := range []struct {
		later time.Duration
		want  string
	}{
		{2 * time.Second, "  [E1] no pod at 2026-12-24 16:30:02, when we looked\n"},
		{3 * time.Hour, "  [E1] no pod at 2026-12-24 19:30:00, when we looked; that is after the window, so this does not say if there was one then\n"},
	} {
		got := write(t, testRun(), []incident.Evidence{logFact("E1", "", incident.LogNoPod, until.Add(tt.later), time.Time{}, incident.Log{})}, "runs/x")
		if !strings.Contains(got, tt.want) {
			t.Errorf("brief is:\n%s\nwant in it: %s", got, tt.want)
		}
	}
}

// Every reason has its own text, and none is shown as it is in the file.
func TestNotReadText(t *testing.T) {
	seen := map[string]bool{}
	for _, reason := range []incident.NotRead{incident.NotReadNotRunning, incident.NotReadStartedLater, incident.NotReadEndedEarlier,
		incident.NotReadGone, incident.NotReadTooSlow, incident.NotReadTooMany, incident.NotReadFailed} {
		text := notReadText(testRun(), incident.Fact{Time: until, Log: &incident.Log{NotRead: reason}})
		if seen[text] || strings.Contains(text, string(reason)+" ") || text == string(reason) {
			t.Errorf("%s: %q", reason, text)
		}
		seen[text] = true
	}
}
