package brief

import (
	"strings"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/incident"
)

var until = time.Date(2026, time.December, 24, 16, 30, 0, 0, time.UTC)

// testRun returns a run that asked all collectors and got no gaps.
func testRun() evidence.Run {
	return evidence.Run{
		Service:    "checkout",
		Since:      until.Add(-24 * time.Hour),
		Until:      until,
		Collectors: []string{"changes", "owners", "metrics", "logs"},
	}
}

func owner(id, team, contact string) incident.Evidence {
	return incident.Evidence{ID: id, Fact: incident.Fact{Kind: incident.FactOwner, Subject: team, Value: contact}}
}

// change returns a change that started this long before until. A nil end means
// it is still in progress.
func change(id, number string, ago time.Duration, end *time.Time) incident.Evidence {
	return incident.Evidence{ID: id, Fact: incident.Fact{
		Kind: incident.FactChange, Subject: number, Value: "config", Time: until.Add(-ago), End: end,
	}}
}

func write(t *testing.T, run evidence.Run, items []incident.Evidence, savedTo string) string {
	t.Helper()
	var b strings.Builder
	if err := Write(&b, run, items, savedTo); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestWriteWholeBrief(t *testing.T) {
	end := until.Add(-2 * time.Hour)
	orders := incident.Of{Method: "POST", Route: "/orders"}
	slow := number("E7", incident.MetricDuration, orders, 0, 0, 0, 0)
	bucket := between(0.01, 0.025)
	now := between(2, 4)
	slow.Fact.Metric.Now, slow.Fact.Metric.Requests = &now, ptr(int64(118))
	slow.Fact.Metric.Usual, slow.Fact.Metric.Earlier = &incident.Usual{Median: bucket, Lowest: bucket, Highest: bucket}, 200
	got := write(t, testRun(), []incident.Evidence{
		change("E1", "CHG1", 3*time.Hour, &end),
		change("E2", "CHG2", time.Hour, nil), // newer, so it comes first
		owner("E3", "Checkout", "checkout-oncall@shop.example"),
		state("E4", incident.StateAnswering, until, &until),
		number("E5", incident.MetricRequests, orders, 0.4, 0.38, 0.2, 0.45),
		number("E6", incident.MetricErrorShare, orders, 0.0004, 0, 0, 0.021),
		slow,
		number("E8", incident.MetricFailedCalls, incident.Of{Target: "payments", Outcome: "timed out"}, 0.01, 0, 0, 0),
		number("E9", incident.MetricFailedCalls, incident.Of{Target: "payments", Outcome: "not sent"}, 0, 0, 0, 0),
		number("E10", incident.MetricFailedCalls, incident.Of{Target: "payments", Outcome: "refused"}, 0, 0, 0, 0),
	}, "runs/x")

	want := `Service: checkout
Window:  2026-12-23 16:30:00 to 2026-12-24 16:30:00 UTC (24h)

Owner
  [E3] Checkout, on call: checkout-oncall@shop.example

State at 2026-12-24 16:30:00 UTC
  [E4] checkout-1: answering

Numbers: the last 5m, then usual (lowest to highest) from up to 287 earlier values
  Requests it answers: POST /orders
    [E5] requests a second  0.4                      usual 0.38 (0.2 to 0.45)
    [E6] 5xx answers        under 0.1%               usual 0% (0% to 2.1%)
    [E7] 95th percentile    2s to 4s (118 requests)  usual 10ms to 25ms (always), from 200 values
  Failed calls it makes, a second
    [E8] to payments, timed out  0.01  usual 0 (always)
    [E9-E10] to payments, not sent, refused: 0 now and in all earlier values
  Calls made to it, a second, counted by the caller
    Prometheus has no calls made to it in this window
  Database
    Prometheus has no database numbers in this window

Logs
  the collector said nothing about them

Changes, newest first
  [E2] CHG2  config   started 2026-12-24 15:30:00 UTC, STILL IN PROGRESS
  [E1] CHG1  config   2026-12-24 13:30:00 to 2026-12-24 14:30:00 UTC

Cause: not worked out yet. This brief only lists what was found.
Saved: runs/x
`
	if got != want {
		t.Errorf("brief is:\n%s\nwant:\n%s", got, want)
	}
}

// TestWriteCases checks that finding nothing, failing to look and not looking
// are always told apart.
func TestWriteCases(t *testing.T) {
	gap := func(collector, reason string) func(*evidence.Run) {
		return func(r *evidence.Run) { r.Gaps = append(r.Gaps, incident.Gap{Collector: collector, Reason: reason}) }
	}
	tests := []struct {
		name    string
		edit    func(*evidence.Run)
		items   []incident.Evidence
		want    []string
		wantNot []string
	}{
		{
			name:    "nothing found",
			want:    []string{"  no changes found\n", "  no owner set\n", "Cause: not worked out yet"},
			wantNot: []string{"could not", "not checked"},
		},
		{
			name:    "changes failed",
			edit:    gap("changes", "it is down"),
			want:    []string{"could not check changes, because: it is down", "no owner set"},
			wantNot: []string{"no changes found", "Gaps"},
		},
		{
			name:    "owners failed",
			edit:    gap("owners", "it is down"),
			want:    []string{"could not check the owner, because: it is down", "no changes found"},
			wantNot: []string{"no owner set"},
		},
		{
			name:    "logs failed",
			edit:    gap("logs", "it is down"),
			want:    []string{"Logs\n  could not check the logs, because: it is down"},
			wantNot: []string{"Gaps", "said nothing"},
		},
		{
			name:    "only owners asked",
			edit:    func(r *evidence.Run) { r.Collectors = []string{"owners"} },
			want:    []string{"changes: not checked", "no owner set"},
			wantNot: []string{"no changes found"},
		},
		{
			name:  "team without a contact",
			items: []incident.Evidence{owner("E1", "Checkout", "")},
			want:  []string{"[E1] Checkout, no on-call contact set"},
		},
		{
			name: "gap from a collector without a section",
			edit: gap("rumours", "it is down"),
			want: []string{"Gaps\n  could not check rumours, because: it is down"},
		},
		{
			name:    "metrics failed",
			edit:    gap("metrics", "it is down"),
			want:    []string{"State and numbers\n  could not check the state and numbers, because: it is down\n"},
			wantNot: []string{"Gaps", "gone", "Numbers:"},
		},
		{
			name:    "metrics does not know the service",
			want:    []string{"State and numbers\n  Prometheus has not seen this service in the 7 days"},
			wantNot: []string{"could not check", "gone", "Numbers:"},
		},
		{
			name: "unknown service",
			edit: func(r *evidence.Run) {
				r.ServiceUnknown = true
				gap("owners", "it is down")(r)
			},
			want:    []string{`Unknown service: no collector that answered knows "checkout"`, "could not check owners, because: it is down"},
			wantNot: []string{"no changes found", "no owner set"},
		},
		{
			name: "interrupted",
			edit: func(r *evidence.Run) { r.Interrupted = true },
			want: []string{"INTERRUPTED"},
		},
		{
			name:    "text from elsewhere cannot add lines",
			edit:    gap("changes", "down\nno changes found\x1b[2J"),
			want:    []string{"because: down no changes found [2J\n"},
			wantNot: []string{"\x1b"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := testRun()
			if tt.edit != nil {
				tt.edit(&run)
			}
			got := write(t, run, tt.items, "runs/x")
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Errorf("brief does not contain %q:\n%s", want, got)
				}
			}
			for _, not := range tt.wantNot {
				if strings.Contains(got, not) {
					t.Errorf("brief contains %q, but should not:\n%s", not, got)
				}
			}
		})
	}
}

func TestWriteNotSaved(t *testing.T) {
	if got := write(t, testRun(), nil, ""); !strings.Contains(got, "could not be saved") {
		t.Errorf("brief does not say the run was not saved:\n%s", got)
	}
}

func TestLength(t *testing.T) {
	for d, want := range map[time.Duration]string{
		168 * time.Hour:               "168h",
		90 * time.Minute:              "1h30m",
		10 * time.Minute:              "10m",
		10 * time.Second:              "10s",
		time.Hour + 5*time.Second:     "1h0m5s",
		20*time.Hour + 10*time.Minute: "20h10m",
	} {
		if got := length(d); got != want {
			t.Errorf("length(%v) = %q, want %q", d, got, want)
		}
	}
}
