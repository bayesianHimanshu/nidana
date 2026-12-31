// Package prom is a small read-only client for Prometheus's HTTP API. It only
// ever sends GET requests, and only to two places: query, which asks about one
// moment or for the collected values before it, and query_range, which asks about many moments at equal steps.
//
// Its main rule is that a problem is always an error. If the answer is late,
// broken, too big or comes with a warning, the caller gets an error and no
// numbers, never an empty result that looks like a real answer.
package prom

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultTimeout is how long one query may take.
const DefaultTimeout = 3 * time.Second

// maxBody is the most we read of one answer, in bytes. A day of 5-minute values
// is about 11 KB for each series.
const maxBody = 2 << 20 // 2 MiB

// Client asks one Prometheus server.
type Client struct {
	baseURL string
	timeout time.Duration
	http    *http.Client
}

// New returns a client for the server at baseURL, such as
// "http://127.0.0.1:9090". Each query gives up after timeout.
func New(baseURL string, timeout time.Duration) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("the URL of Prometheus: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("the URL of Prometheus, %q, must look like http://host:port", baseURL)
	}
	return &Client{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		timeout: timeout,
		http: &http.Client{
			// Do not follow a redirect to somewhere else. It is then an
			// answer with a status other than 200, which is an error.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Query returns the value of expr at one moment, for each series. An empty list
// means Prometheus looked and has no data for it.
//
// The time is not optional: without one, Prometheus would answer about now,
// even if the caller is looking at the past.
//
// If the query ran out of time, errors.Is(err, context.DeadlineExceeded) is true.
func (c *Client) Query(ctx context.Context, expr string, at time.Time) ([]Series, error) {
	return c.get(ctx, expr, "query", url.Values{"time": {format(at)}}, grid{start: at, end: at})
}

// QueryRange returns the values of expr from start to end, both included, one
// for every step. A series has no point for a moment at which it has no value.
//
// If the query ran out of time, errors.Is(err, context.DeadlineExceeded) is true.
func (c *Client) QueryRange(ctx context.Context, expr string, start, end time.Time, step time.Duration) ([]Series, error) {
	if step <= 0 || end.Before(start) {
		return nil, fmt.Errorf("asking Prometheus for %s: bad range, %s to %s every %s", expr, start, end, step)
	}
	params := url.Values{
		"start": {format(start)},
		"end":   {format(end)},
		"step":  {fmt.Sprint(step.Seconds())},
	}
	return c.get(ctx, expr, "query_range", params, grid{start: start, end: end, step: step})
}

// Samples returns the values that Prometheus itself collected after start and up to
// end, each with the moment it was collected. QueryRange only has values at equal
// steps. selector names the series, such as up{job="shop"}, without any function.
//
// If the query ran out of time, errors.Is(err, context.DeadlineExceeded) is true.
func (c *Client) Samples(ctx context.Context, selector string, start, end time.Time) ([]Series, error) {
	seconds := int(end.Sub(start) / time.Second)
	if seconds <= 0 {
		return nil, fmt.Errorf("asking Prometheus for %s: bad range, %s to %s", selector, start, end)
	}
	expr := fmt.Sprintf("%s[%ds]", selector, seconds)
	return c.get(ctx, expr, "query", url.Values{"time": {format(end)}}, grid{start: start, end: end, collected: true})
}

// format writes a time the way Prometheus reads it.
func format(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// get sends one request and reads the answer. asked is the times we asked for.
func (c *Client) get(ctx context.Context, expr, endpoint string, params url.Values, asked grid) ([]Series, error) {
	// The deadline covers reading the body too, not only the first byte.
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	params.Set("query", expr)
	// Prometheus should stop working on it too when we stop waiting.
	params.Set("timeout", c.timeout.String())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/v1/"+endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("asking Prometheus for %s: %w", expr, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		// Do's error repeats the whole long URL. Keep only what went wrong.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("asking Prometheus for %s: %w", expr, err)
	}
	defer func() { _ = resp.Body.Close() }() // we only read, so a failed close loses nothing

	series, err := read(resp, asked)
	if err != nil {
		return nil, fmt.Errorf("reading Prometheus's answer for %s: %w", expr, err)
	}
	return series, nil
}

// read checks a response and returns its series.
func read(resp *http.Response, asked grid) ([]Series, error) {
	// Read one byte more than allowed, so that a body that is too big can be
	// told apart from one that just fits.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("answer is bigger than %d bytes", maxBody)
	}
	return parse(resp.StatusCode, resp.Status, body, asked)
}
