package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Endpoint is where OpenRouter answers.
const Endpoint = "https://openrouter.ai/api/v1/chat/completions"

const (
	maxCall     = 3 * time.Minute  // for the whole call, with the wait and the second try
	maxWait     = 30 * time.Second // the longest wait before a second try
	maxResponse = 1 << 20          // bytes; a real one is a few KB
)

// Client asks a model through OpenRouter.
type Client struct {
	endpoint string
	key      string
	http     *http.Client
	maxCall  time.Duration
	wait     func(context.Context, time.Duration) error
}

// NewClient returns a client that sends key to endpoint, and nowhere else.
func NewClient(endpoint, key string) (*Client, error) {
	if key == "" {
		return nil, errors.New("there is no API key")
	}
	// Such a key cannot be sent. Say so here, without showing it.
	if strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return nil, errors.New("the API key contains a space, a line break or another character that no key has")
	}
	return &Client{
		endpoint: endpoint,
		key:      key,
		// A redirect would send the evidence to an address we did not choose, so
		// do not follow one. It then counts as a failure, like any other 3xx.
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		maxCall: maxCall,
		wait:    wait,
	}, nil
}

// Request is one question.
type Request struct {
	Model      string
	System     string // our instructions
	User       string // what they are about
	SchemaName string
	Schema     json.RawMessage // the JSON schema that the answer must follow
	MaxTokens  int             // the most the model may write, reasoning included
}

// Response is what came back. After a failure, it holds what there is.
type Response struct {
	Status       int      `json:"status"`        // the HTTP status
	Model        string   `json:"model"`         // the model that answered
	FinishReason string   `json:"finish_reason"` // why it stopped
	InputTokens  int      `json:"input_tokens"`
	OutputTokens int      `json:"output_tokens"` // reasoning included
	Cost         *float64 `json:"cost"`          // in US dollars; null if OpenRouter did not say
	Content      string   `json:"content"`       // the answer itself
	Body         string   `json:"body"`          // everything that was sent, as text
	FirstTry     string   `json:"first_try"`     // why the first try failed, if this is the second
}

// Ask sends one question and waits for the whole answer. It tries a second time
// only if OpenRouter is busy and says to come back soon.
//
// If a response came back, it is returned even if there is an error too, because
// a failed call can cost money. Without one, the response is nil.
func (c *Client) Ask(ctx context.Context, q Request) (*Response, error) {
	body, err := json.Marshal(newPayload(q))
	if err != nil {
		return nil, fmt.Errorf("writing the question: %w", err)
	}

	callCtx, cancel := context.WithTimeout(ctx, c.maxCall)
	defer cancel()

	resp, retryAfter, err := c.try(callCtx, body)
	if err != nil && retryAfter >= 0 {
		// If we are stopped while waiting, the first failure is what there is.
		if c.wait(callCtx, retryAfter) == nil {
			first := err.Error()
			var second *Response
			second, _, err = c.try(callCtx, body)
			if second != nil { // if not, the first response is still what there is
				resp = second
			}
			resp.FirstTry = first
		}
	}

	switch {
	case err == nil:
		return resp, nil
	case ctx.Err() != nil:
		return resp, fmt.Errorf("interrupted; the call may still cost money: %w", ctx.Err())
	case callCtx.Err() != nil:
		return resp, fmt.Errorf("no answer within %s; the call may still cost money: %w", c.maxCall, callCtx.Err())
	}
	return resp, err
}

// try sends the question once. retryAfter is how long to wait before a second
// try, or negative if there should be none.
func (c *Client) try(ctx context.Context, body []byte) (resp *Response, retryAfter time.Duration, err error) {
	const never = -1
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, never, c.hideKey(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")

	sent, err := c.http.Do(req)
	if err != nil {
		return nil, never, c.hideKey(err)
	}
	defer func() { _ = sent.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(sent.Body, maxResponse+1))
	tooLong := len(raw) > maxResponse
	if tooLong {
		raw = raw[:maxResponse]
	}
	// From here on, only text without the key is used.
	text := c.withoutKey(string(raw))
	resp = &Response{Status: sent.StatusCode, Body: text}
	switch {
	case err != nil:
		return resp, never, fmt.Errorf("the response was cut short: %w", c.hideKey(err))
	case tooLong:
		return resp, never, fmt.Errorf("the response is larger than %d bytes", maxResponse)
	}

	err = c.read(resp)
	if err != nil && (sent.StatusCode == http.StatusTooManyRequests || sent.StatusCode == http.StatusServiceUnavailable) {
		return resp, parseRetryAfter(sent.Header.Get("Retry-After"), time.Now()), err
	}
	return resp, never, err
}

// parseRetryAfter reads a Retry-After header: a number of seconds, or a date. It
// returns a negative time if there is none that is short enough to wait for.
func parseRetryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.Atoi(value); err == nil {
		// Compare before multiplying: a huge number would overflow.
		if seconds < 0 || seconds > int(maxWait/time.Second) {
			return -1
		}
		return time.Duration(seconds) * time.Second
	}
	at, err := http.ParseTime(value)
	if err != nil {
		return -1
	}
	d := max(at.Sub(now), 0) // a date in the past means now
	if d > maxWait {
		return -1
	}
	return d
}

// wait returns after d, or with an error as soon as ctx is done.
func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// withoutKey blanks out the key, in case the other side repeats it.
func (c *Client) withoutKey(s string) string {
	return strings.ReplaceAll(s, c.key, "[API key]")
}

// hideKey returns err without the key in its text. The result no longer wraps
// err, because the original could still be printed.
func (c *Client) hideKey(err error) error {
	return errors.New(c.withoutKey(err.Error()))
}
