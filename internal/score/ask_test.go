package score

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/evidence"
	"github.com/bayesianHimanshu/nidana/internal/llm"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

// saveRun saves a run about the catalog, with one change that started at planted.
func saveRun(t *testing.T, since, until time.Time) string {
	t.Helper()
	var store evidence.Store
	e := changeAt("", "CHG7", planted)
	e.Raw = json.RawMessage(`{"short_description":"Raise the page size"}`)
	store.Add(e)
	folder, err := evidence.Save(t.TempDir(), runAt(since, until), &store)
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

// twoJobs returns a faulty and a healthy run.
func twoJobs(t *testing.T) []Job {
	t.Helper()
	jobs, refused := Prepare([]string{saveRun(t, at(8, 0), at(13, 0)), saveRun(t, at(15, 0), at(16, 0))}, []truth.Record{record()})
	if len(jobs) != 2 || len(refused) != 0 || jobs[0].Label.Kind != Faulty || jobs[1].Label.Kind != Healthy {
		t.Fatalf("jobs = %+v, refused = %+v; want a faulty and a healthy one", jobs, refused)
	}
	return jobs
}

const suspectsE1 = `{"outcome":"likely_cause","summary":"It is slow.","claims":[{"text":"It changed.","evidence":["E1"]}],` +
	`"suspected_change":"E1","confidence":"high","could_not_check":[],"next_check":"Look."}`

// reply is a made-up answer that costs this much, or does not say so.
func reply(content, cost string) string {
	if cost != "" {
		cost = `,"cost":` + cost
	}
	quoted, err := json.Marshal(content)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf(`{"model":"m","choices":[{"finish_reason":"stop","message":{"content":%s}}],"usage":{"prompt_tokens":9,"completion_tokens":4%s}}`, quoted, cost)
}

// options asks a test server. Its handler gets the number of the call, from 1.
func options(t *testing.T, tries int, maxCost float64, h func(w http.ResponseWriter, r *http.Request, call int)) Options {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h(w, r, int(calls.Add(1)))
	}))
	t.Cleanup(srv.Close)
	client, err := llm.NewClient(srv.URL, "made-up-key")
	if err != nil {
		t.Fatal(err)
	}
	return Options{Client: client, Model: "m", Tries: tries, MaxCost: maxCost, Now: time.Now}
}

func always(body string) func(http.ResponseWriter, *http.Request, int) {
	return func(w http.ResponseWriter, _ *http.Request, _ int) { _, _ = io.WriteString(w, body) }
}

func TestAskAll(t *testing.T) {
	opts := options(t, 3, 1, always(reply(suspectsE1, "0.001")))
	done := 0
	opts.Done = func(Try) { done++ }
	tries, spent, stopped := AskAll(t.Context(), t.Context(), twoJobs(t), opts)
	if len(tries) != 6 || done != 6 || stopped != "" {
		t.Fatalf("%d tries, %d reported, stopped = %q; want all 6", len(tries), done, stopped)
	}
	for i, try := range tries {
		want := Right // the first run is faulty, and E1 is its true change
		if i >= 3 {
			want = FalseAlarm
		}
		if try.Job != i/3 || try.Number != i%3+1 || try.Verdict != want {
			t.Errorf("try %d = run %d, number %d, %s; want them in order, and %s", i, try.Job, try.Number, try.Verdict, want)
		}
	}
	if spent.Known < 0.00599 || spent.Known > 0.00601 || spent.Unpriced != 0 || spent.Guessed != 0 {
		t.Errorf("spent = %+v, want 6 times 0.001", spent)
	}
}

// TestAtMostFour holds every call until the test lets it go.
func TestAtMostFour(t *testing.T) {
	arrived, release := make(chan bool), make(chan bool)
	opts := options(t, 5, 1, func(w http.ResponseWriter, _ *http.Request, _ int) {
		select {
		case arrived <- true:
			<-release
		case <-t.Context().Done(): // the test has failed; do not hang
		}
		_, _ = io.WriteString(w, reply(suspectsE1, "0.001"))
	})
	finished := make(chan int)
	go func() {
		tries, _, _ := AskAll(t.Context(), t.Context(), twoJobs(t), opts)
		finished <- len(tries)
	}()

	for range maxCalls {
		<-arrived
	}
	for range 10 - maxCalls {
		// All places are taken, so nobody else comes. After one leaves, one does.
		select {
		case <-arrived:
			close(release)
			t.Fatal("a fifth call at the same time")
		case <-time.After(20 * time.Millisecond):
		}
		release <- true
		<-arrived
	}
	for range maxCalls {
		release <- true
	}
	if n := <-finished; n != 10 {
		t.Errorf("%d tries, want 10", n)
	}
}

func TestLimits(t *testing.T) {
	good := func(cost string) string { return reply(suspectsE1, cost) }
	tests := []struct {
		name         string
		maxCost      float64
		h            func(http.ResponseWriter, *http.Request, int)
		wantCalls    int // 4 start at once, and then one for each that comes back below the limit
		wantUnpriced int
		wantGuessed  float64
		wantStopped  string
	}{
		{"the limit", 0.25, always(good("0.1")), 6, 0, 0, "cost limit"},
		{"exactly the limit", 0.5, always(good("0.25")), 5, 0, 0, "cost limit"},
		{"no cost at all", 1, always(good("")), 6, 6, 0.06, "without a cost"},
		{"no cost at all, and a low limit", 0.02, always(good("")), 5, 5, 0.05, "cost limit"},
		{"a negative cost is no cost", 1, always(good("-5")), 6, 6, 0.06, "without a cost"},
		{"every call fails", 1, func(w http.ResponseWriter, _ *http.Request, _ int) { w.WriteHeader(401) }, 6, 6, 0.06, "without a cost"},
		{"a free model", 0.01, always(good("0")), 20, 0, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tries, spent, stopped := AskAll(t.Context(), t.Context(), twoJobs(t), options(t, 10, tt.maxCost, tt.h))
			if len(tries) != tt.wantCalls || spent.Unpriced != tt.wantUnpriced || !strings.Contains(stopped, tt.wantStopped) || (stopped == "") != (tt.wantStopped == "") {
				t.Errorf("%d calls, spent %+v, stopped = %q; want %d calls, %d without a cost and %q", len(tries), spent, stopped, tt.wantCalls, tt.wantUnpriced, tt.wantStopped)
			}
			if d := spent.Guessed - tt.wantGuessed; d > 1e-9 || d < -1e-9 {
				t.Errorf("guessed = %v, want %v", spent.Guessed, tt.wantGuessed)
			}
			// Stopping early leaves about the same number of tries for each run.
			if n := count(tries); n.Answers()+n.Failed != len(tries) {
				t.Errorf("counts = %+v, want all %d calls", n, len(tries))
			}
			first := 0
			for _, try := range tries {
				if try.Job == 0 {
					first++
				}
			}
			if d := first - (len(tries) - first); d < 0 || d > 1 {
				t.Errorf("%d of %d tries are about the first run, want half", first, len(tries))
			}
		})
	}
}

func TestMissingCostIsGuessedHigh(t *testing.T) {
	var s Spent
	dearest := 0.0
	cost := func(v float64) *float64 { return &v }
	for _, c := range []*float64{nil, cost(0.03), cost(0.002), nil} {
		try := answered("not_clear", "")
		try.Response = &llm.Response{Cost: c}
		s.add(try, &dearest)
	}
	// $0.01 while nothing was known, and then the highest cost so far.
	if d := s.Guessed - 0.04; d > 1e-9 || d < -1e-9 || s.Unpriced != 2 {
		t.Errorf("spent = %+v, want 0.04 guessed for 2 calls", s)
	}
}

func TestInterrupted(t *testing.T) {
	// The first Ctrl+C: no new calls, but those under way can finish.
	stop, stopNow := context.WithCancel(t.Context())
	var once sync.Once
	tries, _, stopped := AskAll(stop, t.Context(), twoJobs(t), options(t, 10, 1, func(w http.ResponseWriter, _ *http.Request, _ int) {
		once.Do(stopNow)
		<-stop.Done()
		_, _ = io.WriteString(w, reply(suspectsE1, "0.001"))
	}))
	if len(tries) != maxCalls || count(tries).Failed != 0 || !strings.Contains(stopped, "interrupted") {
		t.Errorf("%d tries, counts = %+v, stopped = %q; want the 4 under way, with answers", len(tries), count(tries), stopped)
	}

	// The second: those under way are cancelled, but what came back is kept.
	stop, stopNow = context.WithCancel(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	opts := options(t, 10, 1, func(w http.ResponseWriter, r *http.Request, call int) {
		if call == 1 {
			_, _ = io.WriteString(w, reply(suspectsE1, "0.001"))
			return
		}
		_, _ = io.Copy(io.Discard, r.Body) // or the server does not notice that we left
		<-r.Context().Done()
	})
	opts.Done = func(Try) { stopNow(); cancel() }
	tries, _, stopped = AskAll(stop, ctx, twoJobs(t), opts)
	if c := count(tries); len(tries) != maxCalls || c.Answers() != 1 || c.Failed != 3 || !strings.Contains(stopped, "interrupted") {
		t.Errorf("%d tries, counts = %+v, stopped = %q; want 1 answer and 3 failed calls", len(tries), c, stopped)
	}

	// Stopped before it began.
	if tries, _, stopped := AskAll(stop, t.Context(), twoJobs(t), opts); len(tries) != 0 || stopped == "" {
		t.Errorf("%d tries, stopped = %q; want none", len(tries), stopped)
	}
}

func TestPrepare(t *testing.T) {
	good := saveRun(t, at(8, 0), at(13, 0))
	over := saveRun(t, at(8, 0), at(15, 0))
	empty, err := evidence.Save(t.TempDir(), runAt(at(15, 0), at(16, 0)), &evidence.Store{})
	if err != nil {
		t.Fatal(err)
	}
	jobs, refused := Prepare([]string{good, over, "nowhere", good + "/", empty}, []truth.Record{record()})
	if len(jobs) != 1 || jobs[0].Folder != good || jobs[0].Label.TrueChange != "E1" {
		t.Errorf("jobs = %+v, want only the first run", jobs)
	}
	var reasons []string
	for _, r := range refused {
		reasons = append(reasons, r.Reason)
	}
	for i, want := range []string{"already over", "reading the run", "given twice", "no evidence"} {
		if len(reasons) != 4 || !strings.Contains(reasons[i], want) {
			t.Fatalf("refused = %q, want %q at %d", reasons, want, i)
		}
	}
}

// TestTruthStaysOut sends the same run with and without a true cause.
func TestTruthStaysOut(t *testing.T) {
	folder := saveRun(t, at(8, 0), at(13, 0))
	secret := record()
	secret.IncidentID, secret.Fault, secret.Team = "SECRET-1", "SECRET-2", "SECRET-3"

	ask := func(records []truth.Record, want Kind) []string {
		jobs, refused := Prepare([]string{folder}, records)
		if len(jobs) != 1 || jobs[0].Label.Kind != want {
			t.Fatalf("jobs = %+v, refused = %+v; want one %s run", jobs, refused, want)
		}
		var mu sync.Mutex
		var sent []string
		AskAll(t.Context(), t.Context(), jobs, options(t, 2, 1, func(w http.ResponseWriter, r *http.Request, _ int) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			sent = append(sent, fmt.Sprint(r.URL, r.Header.Values("Content-Type"), string(body)))
			mu.Unlock()
			_, _ = io.WriteString(w, reply(suspectsE1, "0.001"))
		}))
		slices.Sort(sent)
		return sent
	}
	with, without := ask([]truth.Record{secret}, Faulty), ask(nil, Healthy)
	if len(with) != 2 || !reflect.DeepEqual(with, without) {
		t.Errorf("the requests differ:\n%q\n%q", with, without)
	}
	if strings.Contains(with[0], "SECRET") {
		t.Errorf("the truth was sent: %s", with[0])
	}
}
