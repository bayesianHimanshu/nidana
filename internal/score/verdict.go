package score

import (
	"math"

	"github.com/bayesianHimanshu/nidana/internal/ask"
	"github.com/bayesianHimanshu/nidana/internal/explain"
)

// Verdict says how good one answer is.
type Verdict string

// The verdicts.
const (
	Right      Verdict = "right"
	Wrong      Verdict = "wrong"       // only for a faulty run
	FalseAlarm Verdict = "false alarm" // only for a healthy run
	Unsure     Verdict = "unsure"      // the outcome is "not clear"
	Failed     Verdict = "failed"      // there is no answer
)

// Judge compares the checked answer of a call with the label of its run.
func Judge(l Label, c ask.Call) Verdict {
	if c.Checked == nil {
		return Failed
	}
	a := c.Checked.Answer
	switch {
	case a.Outcome == explain.NotClear:
		return Unsure
	case l.Kind == Healthy && a.Outcome == explain.NothingWrong:
		return Right
	case l.Kind == Healthy:
		return FalseAlarm
	case a.Outcome == explain.LikelyCause && a.SuspectedChange != nil && *a.SuspectedChange == l.TrueChange:
		return Right
	}
	return Wrong
}

// Try is one call about one run, and how good its answer is.
type Try struct {
	Job     int      `json:"-"` // the position of the run in the jobs
	Number  int      `json:"number"`
	Verdict Verdict  `json:"verdict"`
	Seconds float64  `json:"seconds"` // how long the call took
	Call    ask.Call `json:"call"`
}

// Counts is how often each thing happened.
type Counts struct {
	Right      int `json:"right"`
	Wrong      int `json:"wrong"`
	FalseAlarm int `json:"false_alarm"`
	Unsure     int `json:"unsure"`
	Failed     int `json:"failed"`
	// These two are about answers that are counted above too.
	Overruled int `json:"overruled"` // the check changed the outcome to "not clear"
	Dropped   int `json:"dropped"`   // the check dropped at least one claim
}

// Answers is how many answers there are. A failed call is not an answer.
func (c Counts) Answers() int { return c.Right + c.Wrong + c.FalseAlarm + c.Unsure }

// count adds up the tries.
func count(tries []Try) Counts {
	var c Counts
	for _, t := range tries {
		switch t.Verdict {
		case Right:
			c.Right++
		case Wrong:
			c.Wrong++
		case FalseAlarm:
			c.FalseAlarm++
		case Unsure:
			c.Unsure++
		case Failed:
			c.Failed++
		}
		if checked := t.Call.Checked; checked != nil {
			if checked.Overruled {
				c.Overruled++
			}
			if len(checked.Dropped) > 0 {
				c.Dropped++
			}
		}
	}
	return c
}

// Range is a share that is known only roughly, from 0 to 1.
type Range struct {
	From float64 `json:"from"`
	To   float64 `json:"to"`
}

// wilson returns the 95% Wilson range for the share behind k of n. Unlike the
// simpler formula, it is sensible for few tries, and for 0 of n and n of n too. n
// must be at least 1.
func wilson(k, n int) Range {
	const z = 1.959964 // 95% of a normal distribution is this close to its middle
	share, tries := float64(k)/float64(n), float64(n)
	middle := share + z*z/(2*tries)
	spread := z * math.Sqrt(share*(1-share)/tries+z*z/(4*tries*tries))
	scale := 1 + z*z/tries
	// Rounding can put the ends a hair outside 0 and 1.
	return Range{From: max(0, (middle-spread)/scale), To: min(1, (middle+spread)/scale)}
}
