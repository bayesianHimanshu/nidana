package prom

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// past is the moment the tests ask about. It is long ago, so an answer about
// now would be noticed.
var past = time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC) // 1577934245

func newClient(t *testing.T, timeout time.Duration, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/", timeout)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// answer returns a handler that always sends the same response.
func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func vector(result string) string {
	return `{"status":"success","data":{"resultType":"vector","result":[` + result + `]}}`
}

func matrix(result string) string {
	return `{"status":"success","data":{"resultType":"matrix","result":[` + result + `]}}`
}

func TestQuery(t *testing.T) {
	const raw = `{"metric":{"pod":"a"}, "value":[1577934245,"0.25"]}`
	c := newClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/api/v1/query" || len(q) != 3 ||
			q.Get("query") != `up{service="a"}` || q.Get("time") != "2020-01-02T03:04:05Z" || q.Get("timeout") != "1m0s" {
			t.Errorf("got %s %s", r.Method, r.URL)
		}
		answer(200, vector(raw))(w, r)
	})
	got, err := c.Query(t.Context(), `up{service="a"}`, past)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Labels["pod"] != "a" || len(got[0].Points) != 1 ||
		got[0].Points[0] != (Point{past, 0.25}) || string(got[0].Raw) != raw {
		t.Errorf("got %+v, want one series with 0.25", got)
	}
}

func TestQueryRange(t *testing.T) {
	end := past.Add(10 * time.Minute)
	c := newClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/api/v1/query_range" || len(q) != 5 || q.Get("query") != "x" ||
			q.Get("start") != "2020-01-02T03:04:05Z" || q.Get("end") != "2020-01-02T03:14:05Z" || q.Get("step") != "300" {
			t.Errorf("got %s %s", r.Method, r.URL)
		}
		// Nothing for the second of the three moments.
		answer(200, matrix(`{"metric":{},"values":[[1577934245,"NaN"],[1577934845,"+Inf"]]}`))(w, r)
	})
	got, err := c.QueryRange(t.Context(), "x", past, end, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Points) != 2 {
		t.Fatalf("got %+v, want one series with two values", got)
	}
	if p := got[0].Points; !math.IsNaN(p[0].Value) || !math.IsInf(p[1].Value, 1) || !p[1].Time.Equal(end) {
		t.Errorf("got %+v, want NaN and then +Inf at the end", p)
	}
}

func TestSamples(t *testing.T) {
	c := newClient(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/query" || len(q) != 3 || q.Get("query") != `up{pod="a"}[60s]` || q.Get("time") != "2020-01-02T03:05:05Z" {
			t.Errorf("got %s %s", r.Method, r.URL)
		}
		answer(200, matrix(`{"metric":{"pod":"a"},"values":[[1577934250.123,"1"],[1577934265.127,"0"]]}`))(w, r)
	})
	got, err := c.Samples(t.Context(), `up{pod="a"}`, past, past.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Points) != 2 || got[0].Points[1].Value != 0 || !got[0].Points[0].Time.Equal(past.Add(5123*time.Millisecond)) {
		t.Errorf("got %+v", got)
	}

	for name, body := range map[string]string{
		"a value from before":   matrix(`{"metric":{},"values":[[1577934240,"1"]]}`),
		"a value from after":    matrix(`{"metric":{},"values":[[1577934306,"1"]]}`),
		"values at one moment":  vector(`{"metric":{},"value":[1577934250,"1"]}`),
		"values not in order":   matrix(`{"metric":{},"values":[[1577934265,"1"],[1577934250,"1"]]}`),
		"a series without them": matrix(`{"metric":{}}`),
	} {
		c := newClient(t, time.Minute, answer(200, body))
		if got, err := c.Samples(t.Context(), "up", past, past.Add(time.Minute)); err == nil {
			t.Errorf("%s: got %+v, want an error", name, got)
		}
	}
	if _, err := c.Samples(t.Context(), "up", past, past); err == nil {
		t.Error("no time to look at, and no error")
	}
}

func TestNoDataIsNotAnError(t *testing.T) {
	got, err := newClient(t, time.Minute, answer(200, vector(""))).Query(t.Context(), "x", past)
	if err != nil || len(got) != 0 {
		t.Errorf("got %v, %v; want nothing and no error", got, err)
	}
	// Infos are hints, not warnings.
	info := strings.TrimSuffix(vector(""), "}") + `,"infos":["the name does not end in _total"]}`
	if _, err := newClient(t, time.Minute, answer(200, info)).Query(t.Context(), "x", past); err != nil {
		t.Errorf("an answer with an info: %v, want no error", err)
	}
}

func TestBadAnswers(t *testing.T) {
	good := `{"metric":{},"value":[1577934245,"1"]}`
	tests := []struct {
		name   string
		status int
		body   string
		want   string // a part of the error
	}{
		{"bad query", 400, `{"status":"error","errorType":"bad_data","error":"parse error"}`, "400 Bad Request: bad_data: parse error"},
		{"overloaded", 503, "<html>", "503 Service Unavailable"},
		{"redirect", 302, "", "302 Found"},
		{"error with status 200", 200, `{"status":"error","errorType":"timeout","error":"too slow"}`, "timeout: too slow"},
		{"broken JSON", 200, vector(good)[:40], "not the JSON we expect"},
		{"not JSON", 200, "hello", "not the JSON we expect"},
		{"empty object", 200, "{}", "not success"},
		{"warning", 200, strings.TrimSuffix(vector(good), "}") + `,"warnings":["some data is missing"]}`, "some data is missing"},
		{"wrong type", 200, matrix(`{"metric":{},"values":[[1577934245,"1"]]}`), `type "matrix", not "vector"`},
		{"scalar", 200, `{"status":"success","data":{"resultType":"scalar","result":[1577934245,"1"]}}`, `type "scalar"`},
		{"no result", 200, `{"status":"success","data":{"resultType":"vector"}}`, `no "result" list`},
		{"null result", 200, `{"status":"success","data":{"resultType":"vector","result":null}}`, `no "result" list`},
		{"one good series, one without a value", 200, vector(good + `,{"metric":{}}`), "series 2 of 2: it has no labels or no values"},
		{"a histogram instead of a number", 200, vector(`{"metric":{},"histogram":[1577934245,{}]}`), "no labels or no values"},
		{"no labels", 200, vector(`{"value":[1577934245,"1"]}`), "no labels or no values"},
		{"value is not text", 200, vector(`{"metric":{},"value":[1577934245,1]}`), "not a time and a number"},
		{"value is a word", 200, vector(`{"metric":{},"value":[1577934245,"many"]}`), "not a time and a number"},
		{"value without a time", 200, vector(`{"metric":{},"value":["1"]}`), "not a time and a number"},
		{"another time", 200, vector(`{"metric":{},"value":[1577934246,"1"]}`), "did not ask about"},
		{"too big", 200, vector("") + strings.Repeat(" ", maxBody), "bigger than"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := newClient(t, time.Minute, answer(tt.status, tt.body)).Query(t.Context(), "x", past)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, %v; want an error with %q", got, err, tt.want)
			}
		})
	}
}

func TestBadRanges(t *testing.T) {
	for name, values := range map[string]string{
		"between two steps": `[1577934245,"1"],[1577934300,"1"]`,
		"before the start":  `[1577933945,"1"]`,
		"after the end":     `[1577935145,"1"]`,
		"not in order":      `[1577934545,"1"],[1577934245,"1"]`,
		"the same twice":    `[1577934245,"1"],[1577934245,"1"]`,
	} {
		t.Run(name, func(t *testing.T) {
			c := newClient(t, time.Minute, answer(200, matrix(`{"metric":{},"values":[`+values+`]}`)))
			if got, err := c.QueryRange(t.Context(), "x", past, past.Add(10*time.Minute), 5*time.Minute); err == nil {
				t.Errorf("got %v, want an error", got)
			}
		})
	}
	c := newClient(t, time.Minute, func(http.ResponseWriter, *http.Request) { t.Error("Prometheus was asked") })
	if _, err := c.QueryRange(t.Context(), "x", past, past.Add(-time.Second), time.Minute); err == nil {
		t.Error("a range that ends before it starts gave no error")
	}
	if _, err := c.QueryRange(t.Context(), "x", past, past, 0); err == nil {
		t.Error("a range without a step gave no error")
	}
}

func TestTooSlow(t *testing.T) {
	c := newClient(t, 50*time.Millisecond, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	if _, err := c.Query(t.Context(), "x", past); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v, want an error that wraps DeadlineExceeded", err)
	}
}

func TestNothingListens(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	c, err := New(srv.URL, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(t.Context(), "x", past); err == nil || !strings.Contains(err.Error(), "refused") || strings.Contains(err.Error(), "/api/v1/") {
		t.Errorf("got %v, want an error that says why, without the long URL", err)
	}
}

func TestNewRejects(t *testing.T) {
	for _, u := range []string{"", "127.0.0.1:9090", "ftp://host", "http://"} {
		if _, err := New(u, time.Second); err == nil {
			t.Errorf("New(%q) gave no error", u)
		}
	}
}
