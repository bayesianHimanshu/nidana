package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testKey = "sk-or-v1-made-up-key"

// answer is a made-up response in which everything went well.
const answer = `{"id":"gen-1","model":"anthropic/some-model","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"a\":1}"}}],
	"usage":{"prompt_tokens":120,"completion_tokens":30,"cost":0.0012}}`

var question = Request{
	Model: "anthropic/some-model", System: "rules", User: "evidence",
	SchemaName: "answer", Schema: json.RawMessage(`{"type":"object"}`), MaxTokens: 500,
}

// newTestClient returns a client whose waits take no time. They are added to waits.
func newTestClient(t *testing.T, h http.HandlerFunc, waits *[]time.Duration) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, testKey)
	if err != nil {
		t.Fatal(err)
	}
	c.wait = func(_ context.Context, d time.Duration) error {
		if waits != nil {
			*waits = append(*waits, d)
		}
		return nil
	}
	return c
}

func always(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestAsk(t *testing.T) {
	var got map[string]any
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+testKey || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s with headers %v", r.Method, r.Header)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		_, _ = io.WriteString(w, answer)
	}, nil)

	resp, err := c.Ask(t.Context(), question)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != `{"a":1}` || resp.Model != "anthropic/some-model" || resp.InputTokens != 120 || resp.OutputTokens != 30 || resp.Cost == nil || *resp.Cost != 0.0012 {
		t.Errorf("response = %+v", resp)
	}

	want := `{"max_tokens":500,"messages":[{"content":"rules","role":"system"},{"content":"evidence","role":"user"}],"model":"anthropic/some-model",` +
		`"provider":{"data_collection":"deny","require_parameters":true},` +
		`"response_format":{"json_schema":{"name":"answer","schema":{"type":"object"},"strict":true},"type":"json_schema"}}`
	if sent, err := json.Marshal(got); err != nil || string(sent) != want {
		t.Errorf("sent %s (%v)\nwant %s", sent, err, want)
	}
}

func TestFailures(t *testing.T) {
	choice := func(rest string) string {
		return `{"model":"m","choices":[{` + rest + `}],"usage":{"prompt_tokens":9,"completion_tokens":4,"cost":0.5}}`
	}
	tests := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"error at the top", 200, `{"error":{"code":502,"message":"provider is down"}}`, `200, but with an error: "provider is down"`},
		{"error at the top beside an answer", 200, `{"error":{"message":"late"},` + answer[1:], `with an error: "late"`},
		{"error that is only text", 200, `{"error":"oops"}`, "oops"},
		{"error in the choice", 200, choice(`"finish_reason":"stop","error":{"message":"it broke"},"message":{"content":"{}"}`), `failed while it was answering: "it broke"`},
		{"no choices", 200, `{"model":"m","choices":[]}`, "no answer in it"},
		{"nothing at all", 200, `{}`, "no answer in it"},
		{"empty content", 200, choice(`"finish_reason":"stop","message":{"content":" \n"}`), "the answer is empty"},
		{"null content", 200, choice(`"finish_reason":"stop","message":{"content":null}`), "the answer is empty"},
		{"cut off", 200, choice(`"finish_reason":"length","message":{"content":""}`), "limit on tokens"},
		{"refused", 200, choice(`"finish_reason":"content_filter","message":{"content":"no"}`), "refused to answer"},
		{"error as the reason", 200, choice(`"finish_reason":"error","message":{"content":"{}"}`), `finish_reason is "error"`},
		{"no reason", 200, choice(`"message":{"content":"{}"}`), `finish_reason is ""`},
		{"not JSON", 200, `<html>`, "not the JSON we expect"},
		{"cut JSON", 200, answer[:50], "not the JSON we expect"},
		{"key refused", 401, `{"error":{"message":"no such user"}}`, `401 Unauthorized: "no such user"`},
		{"no provider", 404, `{"error":{"message":"No endpoints found"}}`, `404 Not Found: "No endpoints found"`},
		{"broken and not JSON", 500, `<html>`, "500 Internal Server Error: no reason given"},
		{"an answer with a bad status", 500, answer, "500 Internal Server Error"},
		{"control characters", 400, `{"error":{"message":"a\u001b[2Jb"}}`, `"a\x1b[2Jb"`},
		{"too large", 200, strings.Repeat(" ", maxResponse) + answer, "larger than"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tries := 0
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				tries++
				always(tt.status, tt.body)(w, r)
			}, nil)
			resp, err := c.Ask(t.Context(), question)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
			if resp == nil || resp.Status != tt.status || resp.Body == "" || len(resp.Body) > maxResponse {
				t.Errorf("the response is not returned with the error: %+v", resp)
			}
			if strings.Contains(tt.body, `"cost":0.5`) && (resp.Cost == nil || *resp.Cost != 0.5 || resp.OutputTokens != 4) {
				t.Errorf("the cost of the failed call is lost: %+v", resp)
			}
			if tries != 1 {
				t.Errorf("tried %d times, want 1", tries)
			}
		})
	}
}

func TestRetry(t *testing.T) {
	busy := `{"error":{"message":"busy"}}`
	tests := []struct {
		name       string
		status     int
		retryAfter string
		second     int // the status of the second try
		wantTries  int
		wantErr    string
	}{
		{"429, then fine", 429, "7", 200, 2, ""},
		{"503, then fine", 503, "30", 200, 2, ""},
		{"at once", 429, "0", 200, 2, ""},
		{"busy twice", 429, "1", 429, 2, "429"},
		{"broken the second time", 503, "1", 500, 2, "500"},
		{"too long", 429, "31", 200, 1, "429"},
		{"far too long", 429, "9223372036854775807", 200, 1, "429"},
		{"negative", 429, "-1", 200, 1, "429"},
		{"not said", 503, "", 200, 1, "503"},
		{"nonsense", 503, "soon", 200, 1, "503"},
		{"another status", 500, "1", 200, 1, "500"},
		{"another status that means busy", 502, "1", 200, 1, "502"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tries := 0
			var waits []time.Duration
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				tries++
				if body, err := io.ReadAll(r.Body); err != nil || !strings.Contains(string(body), "evidence") {
					t.Errorf("try %d sent %q (%v)", tries, body, err)
				}
				w.Header().Set("Retry-After", tt.retryAfter)
				status, body := tt.status, busy
				if tries > 1 {
					status = tt.second
				}
				if status == 200 {
					body = answer
				}
				always(status, body)(w, r)
			}, &waits)

			resp, err := c.Ask(t.Context(), question)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}
			if tries != tt.wantTries || len(waits) != tt.wantTries-1 {
				t.Errorf("tried %d times and waited %v, want %d tries", tries, waits, tt.wantTries)
			}
			if len(waits) == 1 && fmt.Sprint(waits[0].Seconds()) != tt.retryAfter {
				t.Errorf("waited %s, want %s seconds", waits[0], tt.retryAfter)
			}
			if resp == nil || (resp.FirstTry != "") != (tt.wantTries == 2) {
				t.Errorf("response = %+v, want it to say why there was a second try, if there was one", resp)
			}
		})
	}
}

// TestSecondTryLost cuts the connection during the second try. The first response
// must not be lost with it.
func TestSecondTryLost(t *testing.T) {
	tries := 0
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		tries++
		if tries > 1 {
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Retry-After", "1")
		always(429, `{"error":{"message":"busy"}}`)(w, nil)
	}, nil)
	resp, err := c.Ask(t.Context(), question)
	if err == nil || resp == nil || resp.Status != 429 || !strings.Contains(resp.FirstTry, "busy") {
		t.Errorf("response = %+v, err = %v; want the first response", resp, err)
	}
}

func TestRetryAfterDate(t *testing.T) {
	now := time.Date(2026, time.December, 24, 16, 30, 0, 0, time.UTC)
	for _, tt := range []struct{ in, want time.Duration }{
		{20 * time.Second, 20 * time.Second}, {-time.Hour, 0}, {time.Minute, -1},
	} {
		if got := parseRetryAfter(now.Add(tt.in).Format(http.TimeFormat), now); got != tt.want {
			t.Errorf("a date %s from now = %s, want %s", tt.in, got, tt.want)
		}
	}
}

// TestKeyStaysSecret has the other side repeat the key wherever it can.
func TestKeyStaysSecret(t *testing.T) {
	escaped := `\u0073` + testKey[1:] // the same key, once it is decoded
	tests := map[string]http.HandlerFunc{
		"in an error":         always(401, `{"error":{"message":"bad key `+testKey+`"}}`),
		"in an escaped error": always(401, `{"error":{"message":"bad key `+escaped+`"}}`),
		"in the answer":       always(200, strings.ReplaceAll(answer, "a\\\"", testKey)),
		"as the model":        always(200, strings.ReplaceAll(answer, "anthropic/some-model", escaped)),
		"as the reason":       always(200, strings.ReplaceAll(answer, "stop", escaped)),
		"in broken JSON":      always(200, testKey),
		"in a redirect": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "http://other.example/"+testKey)
			w.WriteHeader(http.StatusFound)
		},
		"in a bad redirect": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "http://[bad/"+testKey)
			w.WriteHeader(http.StatusFound)
		},
	}
	for name, h := range tests {
		t.Run(name, func(t *testing.T) {
			resp, err := newTestClient(t, h, nil).Ask(t.Context(), question)
			got := fmt.Sprintf("%+v %v", resp, err)
			if resp != nil {
				got += resp.Content + resp.Model + resp.FinishReason + resp.Body
			}
			if strings.Contains(got, testKey) {
				t.Errorf("the key is in %s", got)
			}
		})
	}

	// Nobody listens here, so the error is one of Go's own.
	srv := httptest.NewServer(nil)
	srv.Close()
	c, err := NewClient(srv.URL+"/"+testKey, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := c.Ask(t.Context(), question); resp != nil || err == nil || strings.Contains(err.Error(), testKey) {
		t.Errorf("response = %v, err = %v; want only an error, without the key", resp, err)
	}

	for _, bad := range []string{"", testKey + "\n", "sk or", "sk-ключ"} {
		if _, err := NewClient(Endpoint, bad); err == nil || (bad != "" && strings.Contains(err.Error(), bad)) {
			t.Errorf("key %q: err = %v, want one that does not show it", bad, err)
		}
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	followed := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer other.Close()
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}, nil)
	if _, err := c.Ask(t.Context(), question); err == nil || !strings.Contains(err.Error(), "307") || followed {
		t.Errorf("err = %v, followed = %v; want a failure, and no second request", err, followed)
	}
}

func TestTimeLimit(t *testing.T) {
	hang := func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // or the server does not notice that we left
		<-r.Context().Done()
	}
	c := newTestClient(t, hang, nil)
	c.maxCall = 50 * time.Millisecond
	if resp, err := c.Ask(t.Context(), question); resp != nil || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "within 50ms") {
		t.Errorf("response = %v, err = %v; want that it took too long", resp, err)
	}

	// A response that starts and never ends counts as one that came back.
	c = newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, answer[:50])
		w.(http.Flusher).Flush()
		hang(w, r)
	}, nil)
	c.maxCall = 300 * time.Millisecond
	if resp, err := c.Ask(t.Context(), question); !errors.Is(err, context.DeadlineExceeded) || resp == nil || resp.Body != answer[:50] {
		t.Errorf("response = %+v, err = %v; want what came, and that it took too long", resp, err)
	}

	// The wait before a second try counts too. This one uses the real wait.
	c = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "20")
		w.WriteHeader(http.StatusTooManyRequests)
	}, nil)
	c.wait, c.maxCall = wait, 300*time.Millisecond
	if resp, err := c.Ask(t.Context(), question); !errors.Is(err, context.DeadlineExceeded) || resp == nil || resp.Status != 429 {
		t.Errorf("response = %+v, err = %v; want the 429, and that it took too long", resp, err)
	}
}

func TestInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c := newTestClient(t, func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		cancel() // like Ctrl+C while the model is thinking
		<-r.Context().Done()
	}, nil)
	if _, err := c.Ask(ctx, question); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("err = %v, want that it was interrupted", err)
	}
}
