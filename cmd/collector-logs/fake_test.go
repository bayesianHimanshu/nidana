package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/collector"
	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/kube"
)

// until is the end of the window in all tests, and looked is when we look.
var (
	until  = time.Date(2026, time.December, 24, 16, 30, 0, 0, time.UTC)
	looked = until.Add(2 * time.Second)
)

// at is a time of that day, such as "16:20:05.5".
func at(clock string) time.Time {
	t, err := time.Parse("2006-01-02 15:04:05.999999999", "2026-12-24 "+clock)
	if err != nil {
		panic(err)
	}
	return t
}

// fake is a Kubernetes API with the pods of one service.
type fake struct {
	t       *testing.T
	pods    []fakePod
	status  int           // if it is not 0, the answer to everything
	timeout time.Duration // if it is not 0, in place of totalTimeout

	mu    sync.Mutex
	asked []string
}

type fakePod struct {
	name    string
	created string // a time of the day; empty for long ago
	// state and last are JSON, as in a real answer.
	state, last string
	restarts    int
	log         string // as the node has it, each line with its time
	previous    string // the same for the container before
	status      int    // if it is not 0, the answer for its log
	serve       http.HandlerFunc
}

const ranLongAgo = `{"running":{"startedAt":"2026-12-20T00:00:00Z"}}`

func running(since string) string {
	return fmt.Sprintf(`{"running":{"startedAt":%q}}`, at(since).Format(time.RFC3339))
}

func terminated(from, to string) string {
	return fmt.Sprintf(`{"terminated":{"startedAt":%q,"finishedAt":%q,"exitCode":2}}`, at(from).Format(time.RFC3339), at(to).Format(time.RFC3339))
}

// lines makes a log of pairs of a time of the day and a text.
func lines(pairs ...string) string {
	var b strings.Builder
	for i := 0; i < len(pairs); i += 2 {
		fmt.Fprintf(&b, "%s %s\n", at(pairs[i]).Format("2006-01-02T15:04:05.000000000Z07:00"), pairs[i+1])
	}
	return b.String()
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.asked = append(f.asked, r.URL.RequestURI())
	f.mu.Unlock()
	if r.Method != http.MethodGet {
		f.t.Errorf("a %s request", r.Method)
	}
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	if r.URL.Path == "/api/v1/namespaces/shop/pods" {
		if got := r.URL.Query().Get("labelSelector"); got != "app.kubernetes.io/name=checkout" {
			f.t.Errorf("label selector %q", got)
		}
		_, _ = io.WriteString(w, f.list())
		return
	}
	for _, p := range f.pods {
		if r.URL.Path == "/api/v1/namespaces/shop/pods/"+p.name+"/log" {
			p.serveLog(f.t, w, r)
			return
		}
	}
	f.t.Errorf("unexpected request %s", r.URL)
}

func (f *fake) list() string {
	var items []string
	for _, p := range f.pods {
		created := "2026-12-20T00:00:00Z"
		if p.created != "" {
			created = at(p.created).Format(time.RFC3339)
		}
		status := "{}"
		if p.state != "" {
			last := p.last
			if last == "" {
				last = "{}"
			}
			status = fmt.Sprintf(`{"containerStatuses":[{"name":"sidecar","state":{}},{"name":"checkout","restartCount":%d,"state":%s,"lastState":%s}]}`, p.restarts, p.state, last)
		}
		items = append(items, fmt.Sprintf(`{"metadata":{"name":%q,"creationTimestamp":%q},"spec":{"env":"not-for-us"},"status":%s}`, p.name, created, status))
	}
	return `{"kind":"PodList","items":[` + strings.Join(items, ",") + `]}`
}

// serveLog does what a node does: it skips lines before sinceTime, and after
// limitBytes it stops, even within a line.
func (p fakePod) serveLog(t *testing.T, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("timestamps") != "true" || q.Get("container") != "checkout" {
		t.Errorf("unexpected request %s", r.URL)
	}
	if p.status != 0 {
		w.WriteHeader(p.status)
		_, _ = io.WriteString(w, `{"message":"their own text"}`)
		return
	}
	if p.serve != nil && q.Get("limitBytes") == "" {
		p.serve(w, r)
		return
	}
	log := p.log
	if q.Get("previous") == "true" {
		log = p.previous
	}
	if s := q.Get("sinceTime"); s != "" {
		since, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Error(err)
		}
		var rest strings.Builder
		for line := range strings.Lines(log) {
			stamp, _, _ := strings.Cut(line, " ")
			if at, err := time.Parse(time.RFC3339Nano, stamp); err != nil || !at.Before(since) {
				rest.WriteString(line)
			}
		}
		log = rest.String()
	}
	if s := q.Get("limitBytes"); s != "" {
		limit, err := strconv.Atoi(s)
		if err != nil {
			t.Error(err)
		}
		log = log[:min(limit, len(log))]
	}
	_, _ = io.WriteString(w, log)
}

// collectFrom runs the real collector and its HTTP layer against f.
func collectFrom(t *testing.T, f *fake, end time.Time) (status int, evidence []incident.Evidence, body string) {
	t.Helper()
	f.t = t
	srv := httptest.NewServer(f)
	defer srv.Close()
	client, err := kube.New(srv.URL, "shop", "", "")
	if err != nil {
		t.Fatal(err)
	}
	var own bytes.Buffer
	l := &logs{kube: client, timeout: cmp.Or(f.timeout, totalTimeout), now: func() time.Time { return looked }}
	w := httptest.NewRecorder()
	collector.NewHandler(l, slog.New(slog.NewJSONHandler(&own, nil))).ServeHTTP(w, httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/collect?service=checkout&since=%s&until=%s", end.Add(-24*time.Hour).Format(time.RFC3339), end.Format(time.RFC3339)), nil))
	var answer struct {
		Evidence []incident.Evidence `json:"evidence"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	for _, e := range answer.Evidence {
		if err := e.Fact.Check(); err != nil || e.Query == "" || len(e.Raw) == 0 || e.Fact.ServiceID != "checkout" {
			t.Errorf("bad evidence: %v: %+v", err, e)
		}
	}
	return w.Code, answer.Evidence, w.Body.String() + own.String()
}

func mustCollect(t *testing.T, f *fake) []incident.Evidence {
	t.Helper()
	status, evidence, body := collectFrom(t, f, until)
	if status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, body)
	}
	return evidence
}

// short writes facts in a short way, one line for each.
func short(evidence []incident.Evidence) string {
	clock := func(t time.Time) string { return t.Format("15:04:05.999") }
	var b strings.Builder
	for _, e := range evidence {
		l := e.Fact.Log
		fmt.Fprintf(&b, "%s", e.Fact.Value)
		if e.Fact.Subject != "" {
			b.WriteString(" " + e.Fact.Subject)
		}
		if l.Previous {
			b.WriteString(" (previous)")
		}
		switch e.Fact.Value {
		case incident.LogNotRead:
			fmt.Fprintf(&b, ": %s %s", l.NotRead, l.Waiting)
		case incident.LogRead:
			n := *l.Lines
			fmt.Fprintf(&b, ": %s %s to %s %s; %d/%d/%d/%d/%d/%d/%d", l.Covers.Start, clock(l.Covers.From), l.Covers.End, clock(l.Covers.To),
				n.Error, n.Warn, n.Info, n.Debug, n.Other, n.Text, n.Unreadable)
			if l.LeftOut != nil {
				fmt.Fprintf(&b, "; left out %+v", *l.LeftOut)
			}
		case incident.LogMessage:
			m := l.Message
			fmt.Fprintf(&b, ": %s %q %q %dx %s to %s", m.Level, m.Text, m.Error, m.Count, clock(e.Fact.Time), clock(*e.Fact.End))
		}
		b.WriteString("\n")
	}
	return strings.ReplaceAll(b.String(), " \n", "\n")
}
