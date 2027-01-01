package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collect"
	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/prom"
)

func TestStates(t *testing.T) {
	// up gives the pods of checkout. The value is whether they answer.
	up := func(f *fake, pods map[string]float64) {
		f.remove("checkout")
		for name, v := range pods {
			labels := fmt.Sprintf(`"service":"checkout","pod":%q`, name)
			f.series[qUp] = append(f.series[qUp], series{labels, always(v)})
			f.series[qScraped] = append(f.series[qScraped], series{labels, always(ago(time.Second))})
		}
	}
	// Three releases in the last days, each with a pod of its own.
	redeployed := []series{
		{`"pod":"checkout-old"`, always(ago(100 * time.Hour))},
		{`"pod":"checkout-new"`, always(ago(7 * time.Minute))},
		{`"pod":"checkout-older"`, always(ago(150 * time.Hour))},
	}
	tests := []struct {
		name string
		edit func(*fake)
		want []string
	}{
		{"answering", func(*fake) {}, []string{"checkout-1 answering"}},
		{"there but not answering", func(f *fake) { up(f, map[string]float64{"checkout-1": 0}) }, []string{"checkout-1 not answering"}},
		{"one of two answers", func(f *fake) { up(f, map[string]float64{"checkout-b": 0, "checkout-a": 1}) },
			[]string{"checkout-a answering", "checkout-b not answering"}},
		{"redeployed, and running", func(f *fake) {
			up(f, map[string]float64{"checkout-new": 1})
			f.series[qLastSeen], f.series[qLastAnswered] = redeployed, redeployed
		}, []string{"checkout-new answering"}},
		{"redeployed, and now gone", func(f *fake) {
			f.remove("checkout")
			f.series[qLastSeen], f.series[qLastAnswered] = redeployed, redeployed
		}, []string{"checkout-new gone"}},
		{"only an old value left", func(f *fake) {
			f.series[qScraped][0].value = always(ago(3 * time.Minute))
		}, []string{"checkout-1 gone"}},
		{"started seconds ago, so not in the check once a minute", func(f *fake) {
			f.series[qLastSeen], f.series[qLastAnswered] = nil, nil
		}, []string{"checkout-1 answering"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, "checkout")
			tt.edit(f)
			if got := states(mustCollect(t, f)); !slices.Equal(got, tt.want) {
				t.Errorf("states = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTimesOfAState(t *testing.T) {
	f := newFake(t, "checkout")
	f.series[qUp][0].value = always(0)
	f.series[qLastAnswered][0].value = always(ago(6 * time.Minute))
	s := mustCollect(t, f)[0].Fact.State
	if !s.LastSeen.Equal(until) || s.LastAnswered == nil || !s.LastAnswered.Equal(until.Add(-6*time.Minute)) {
		t.Errorf("not answering: %+v, want seen now and answered 6 minutes ago", s)
	}

	f.series[qLastAnswered] = nil
	if s := mustCollect(t, f)[0].Fact.State; s.LastAnswered != nil {
		t.Errorf("never answered: %+v, want null", s)
	}

	f.remove("checkout")
	f.series[qLastSeen][0].value = always(ago(9 * time.Minute))
	e := mustCollect(t, f)[0]
	if s := e.Fact.State; !s.LastSeen.Equal(until.Add(-9*time.Minute)) || s.LastAnswered != nil {
		t.Errorf("gone: %+v, want seen 9 minutes ago", s)
	}
	if raw := string(e.Raw); !strings.Contains(raw, `"up":null`) || !strings.Contains(raw, `"pod":"checkout-1"`) {
		t.Errorf("raw = %s, want no answer for up, and the pod that was seen last", raw)
	}
}

func TestWhenThereIsNoAnswer(t *testing.T) {
	tests := []struct {
		name   string
		edit   func(*fake)
		status int
		want   string
	}{
		{"never seen", func(f *fake) {
			f.remove("checkout")
			f.series[qLastSeen], f.series[qLastAnswered] = nil, nil
		}, 404, "unknown service"},
		{"no data for any service", func(f *fake) { f.series[qUp], f.series[qScraped] = nil, nil }, 502, "no data about any service of the shop at 2020-03-01T12:00:00Z"},
		{"all data is old", func(f *fake) {
			for i := range f.series[qScraped] {
				f.series[qScraped][i].value = always(ago(2 * time.Minute))
			}
		}, 502, "2m0s older than"},
		{"Prometheus started a moment ago", func(f *fake) { f.series[qCoverage][0].value = always(15) }, 502, "only 15 times"},
		{"no answer about how often it collected", func(f *fake) { f.series[qCoverage] = nil }, 502, "only 0 times"},
		{"up is not 0 or 1", func(f *fake) { f.series[qUp][0].value = always(2) }, 502, "do not understand"},
		{"up without a pod", func(f *fake) { f.series[qUp][0].labels = `"service":"checkout"` }, 502, "do not understand"},
		{"the same pod twice", func(f *fake) { f.series[qUp] = append(f.series[qUp], f.series[qUp][0]) }, 502, "more than once"},
	}
	for name := range newQueries(newFake(t, "checkout").request()) {
		tests = append(tests, struct {
			name   string
			edit   func(*fake)
			status int
			want   string
		}{"one query fails: " + name, func(f *fake) { f.failing = name }, 502, "query timed out"})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, "checkout")
			tt.edit(f)
			status, evidence, problem := collectFrom(t, f)
			if status != tt.status || len(evidence) != 0 || !strings.Contains(problem, tt.want) {
				t.Errorf("got %d %q with %d facts, want %d with %q", status, problem, len(evidence), tt.status, tt.want)
			}
		})
	}
}

// A run about the past must ask about the past, in every query.
func TestThePastIsAskedAboutThePast(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]bool{}
	f := newFake(t, "checkout")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		when := q.Get("time")
		if strings.HasSuffix(r.URL.Path, "_range") {
			when = q.Get("start") + " to " + q.Get("end") + " every " + q.Get("step")
		}
		mu.Lock()
		asked[when] = true
		mu.Unlock()
		f.ServeHTTP(w, r)
	}))
	defer srv.Close()
	client, err := prom.New(srv.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	m := &metrics{prom: client, now: time.Now}
	if _, err := m.Collect(t.Context(), f.request()); err != nil {
		t.Fatal(err)
	}
	// 288 values in 24 hours. The first is about the 5 minutes that end at 12:05.
	// The last 2 hours are also asked about minute by minute.
	want := map[string]bool{
		"2020-03-01T12:00:00Z": true,
		"2020-02-29T12:05:00Z to 2020-03-01T12:00:00Z every 300": true,
		"2020-03-01T10:00:00Z to 2020-03-01T12:00:00Z every 60":  true,
	}
	if len(asked) != len(want) {
		t.Errorf("asked about %v, want %v", asked, want)
	}
	for when := range want {
		if !asked[when] {
			t.Errorf("never asked about %s, but about %v", when, asked)
		}
	}
}

func TestHistoryStartsAfterSince(t *testing.T) {
	for _, tt := range []struct{ ago, want time.Duration }{
		{7 * 24 * time.Hour, 24*time.Hour - window}, // at most 24 hours
		{time.Hour, time.Hour - window},
		{14 * time.Minute, window},
		{time.Minute, 0}, // only "now"
		{0, 0},
	} {
		q := newQueries(collector.Request{Service: "checkout", Since: until.Add(-tt.ago), Until: until})[qCoverage]
		if got := until.Sub(q.start); got != tt.want || !q.end.Equal(until) {
			t.Errorf("since %s ago: the values start %s before the end, want %s", tt.ago, got, tt.want)
		}
	}
}

func TestQueriesRunAtTheSameTimeButNotAll(t *testing.T) {
	f := newFake(t, "checkout")
	var mu sync.Mutex
	running, most := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		running++
		most = max(most, running)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		f.ServeHTTP(w, r)
	}))
	defer srv.Close()
	client, err := prom.New(srv.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ask(t.Context(), client, newQueries(f.request())); err != nil {
		t.Fatal(err)
	}
	if most < 2 || most > atOnce {
		t.Errorf("%d queries at the same time, want from 2 to %d", most, atOnce)
	}
}

// Each limit only makes sense if the next one is larger.
func TestLimitsAreInOrder(t *testing.T) {
	const writeTimeout = 10 * time.Second // the WriteTimeout in internal/serve
	const margin = 2 * time.Second        // for our own error to arrive
	if prom.DefaultTimeout >= totalTimeout {
		t.Errorf("one query may take %s, all together %s", prom.DefaultTimeout, totalTimeout)
	}
	if limit := min(collect.Timeout, writeTimeout); totalTimeout+margin > limit {
		t.Errorf("we may take %s, but the answer must be there within %s", totalTimeout, limit)
	}
	const rest = 2 << 10 // bytes for the fact, the query and the names around them
	if largest := maxFacts * (maxRaw + rest); largest > collect.MaxBody {
		t.Errorf("an answer can have %d bytes, but internal/collect reads only %d", largest, collect.MaxBody)
	}
}

func TestTooMuchIsAnError(t *testing.T) {
	r := &report{service: "checkout", until: until}
	fact := incident.Fact{Kind: incident.FactState, Subject: "a", Value: incident.StateAnswering,
		State: &incident.State{LastSeen: until, LastAnswered: &until}}
	big := &prom.Series{Raw: []byte(`"` + strings.Repeat("a", maxRaw) + `"`)}
	if err := r.add(fact, []string{qUp}, map[string]*prom.Series{qUp: big}); err == nil || !strings.Contains(err.Error(), "bigger than") {
		t.Errorf("got %v, want an error about the size", err)
	}
	for range maxFacts {
		if err := r.add(fact, []string{qUp}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.add(fact, []string{qUp}, nil); err == nil {
		t.Error("there is no limit on the number of facts")
	}
}

// The collector relies on monitoring/prometheus.yml. It cannot read it when it
// runs, so this test does.
func TestPrometheusIsSetUpAsWeAssume(t *testing.T) {
	config, err := os.ReadFile("../../monitoring/prometheus.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"scrape_interval: " + scrapeInterval.String(), "time: 7d", "job_name: shop", "target_label: service", "target_label: pod"} {
		if !strings.Contains(string(config), want) {
			t.Errorf("monitoring/prometheus.yml does not have %q", want)
		}
	}
}
