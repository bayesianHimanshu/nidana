// Package snow is a small read-only client for ServiceNow's Table API. It
// only ever sends GET requests.
//
// Its main rule is that a problem is always an error. If the answer is late,
// broken, too big or incomplete, the caller gets an error and no records,
// never a short or empty list that looks like a real answer.
package snow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultTimeout is how long one List call may take. A collector makes up to
// two calls for one request, and internal/serve cuts off a reply after 10
// seconds, so two of these must fit inside that.
const DefaultTimeout = 4 * time.Second

// maxBody is the most we read of one response, in bytes.
const maxBody = 4 << 20 // 4 MiB

// Client reads records from one ServiceNow instance.
type Client struct {
	baseURL string
	timeout time.Duration
	http    *http.Client
}

// New returns a client for the instance at baseURL, such as
// "http://127.0.0.1:8080". Each List call gives up after timeout.
func New(baseURL string, timeout time.Duration) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("ServiceNow URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("ServiceNow URL %q must look like http://host:port", baseURL)
	}
	return &Client{
		baseURL: strings.TrimSuffix(baseURL, "/"),
		timeout: timeout,
		http:    &http.Client{},
	}, nil
}

// List returns every record that matches q, each as the raw JSON ServiceNow
// sent. An empty list means ServiceNow looked and found nothing.
//
// Real ServiceNow ignores filters it does not understand, so the caller must
// still check that each record is one it asked for.
//
// If the call ran out of time, errors.Is(err, context.DeadlineExceeded) is true.
func (c *Client) List(ctx context.Context, q Query) ([]json.RawMessage, error) {
	encoded, err := q.encode()
	if err != nil {
		return nil, err
	}

	// The deadline covers reading the body too, not only the first byte.
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	target := c.baseURL + "/api/now/table/" + url.PathEscape(q.Table) +
		"?" + url.Values{"sysparm_query": {encoded}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("asking ServiceNow for %s: %w", q.Table, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("asking ServiceNow for %s: %w", q.Table, err)
	}
	defer func() { _ = resp.Body.Close() }() // we only read, so a failed close loses nothing

	records, err := readList(resp)
	if err != nil {
		return nil, fmt.Errorf("reading ServiceNow's answer for %s: %w", q.Table, err)
	}
	return records, nil
}

// errorBody is the "error" part of a ServiceNow response.
type errorBody struct {
	Message string `json:"message"`
	Detail  string `json:"detail"`
}

// readList checks a response and returns its records.
func readList(resp *http.Response) ([]json.RawMessage, error) {
	// Read one byte more than allowed, so that a body that is too big can be
	// told apart from one that just fits.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("response is bigger than %d bytes", maxBody)
	}

	var answer struct {
		Result []json.RawMessage `json:"result"`
		Error  *errorBody        `json:"error"`
	}
	jsonErr := json.Unmarshal(body, &answer)

	if resp.StatusCode != http.StatusOK {
		// An error page may not be JSON. The status is still worth reporting.
		if jsonErr == nil && answer.Error != nil {
			return nil, fmt.Errorf("status %s: %s: %s", resp.Status, answer.Error.Message, answer.Error.Detail)
		}
		return nil, fmt.Errorf("status %s", resp.Status)
	}
	if jsonErr != nil {
		return nil, fmt.Errorf("response is not the JSON we expect: %w", jsonErr)
	}
	// A 200 can still carry an error, for example if a query was cancelled
	// part-way through.
	if answer.Error != nil {
		return nil, fmt.Errorf("status 200 with an error: %s: %s", answer.Error.Message, answer.Error.Detail)
	}
	// "result": [] gives an empty slice, but a missing or null result gives nil.
	if answer.Result == nil {
		return nil, errors.New(`response has no "result" list`)
	}

	// X-Total-Count counts every match, including any left out of this reply.
	header := resp.Header.Get("X-Total-Count")
	total, err := strconv.Atoi(header)
	if err != nil {
		return nil, fmt.Errorf("cannot tell if the list is complete: X-Total-Count is %q", header)
	}
	if total != len(answer.Result) {
		return nil, fmt.Errorf("list is not complete: got %d records, but X-Total-Count is %d", len(answer.Result), total)
	}
	return answer.Result, nil
}
