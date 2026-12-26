// Package call lets one of the shop's services call another, and says clearly
// what went wrong when that fails.
package call

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"time"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

// maxAnswer is the most we read of an answer.
const maxAnswer = 1 << 20

// StatusClientGone is what we log when whoever called us hung up before we
// could answer. It is not a standard code; nginx uses it for the same thing.
// Without it, this would look like a fault in one of our services.
const StatusClientGone = 499

// Client calls one service.
type Client struct {
	service string // such as "payments", for errors and metrics
	baseURL string
	metrics *Metrics
	HTTP    *http.Client // makes the requests; tests replace it
}

// New returns a client for the service at baseURL, such as
// "http://127.0.0.1:8093". It counts its calls in m.
func New(service, baseURL string, m *Metrics) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("URL of %s: %w", service, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("URL of %s: %q must look like http://host:port", service, baseURL)
	}
	m.start(service)
	return &Client{service: service, baseURL: baseURL, metrics: m, HTTP: &http.Client{}}, nil
}

// Kind is the way a call failed.
type Kind int

// The ways a call can fail.
const (
	NotSent   Kind = iota // we never connected, so the service did nothing
	Refused               // the service answered with an error
	BadAnswer             // it reported success, but we cannot use the answer
	TimedOut              // no answer in time
	Cut                   // the connection broke before the whole answer arrived
	Cancelled             // whoever called us hung up
)

// kindNames are the values of the label "outcome". They must stay in the same
// order as the kinds above.
var kindNames = [...]string{"not sent", "refused", "bad answer", "timed out", "cut", "cancelled"}

func (k Kind) String() string { return kindNames[k] }

// Error is a failed call.
type Error struct {
	Service string
	Kind    Kind
	Status  int       // the status of the answer, for Refused
	Answer  api.Error // the body of the answer, for Refused; may be empty
	Err     error     // the cause, except for Refused
}

func (e *Error) Error() string {
	switch e.Kind {
	case Refused:
		return fmt.Sprintf("%s answered %d %s", e.Service, e.Status, e.Answer.Code)
	case NotSent:
		return fmt.Sprintf("cannot reach %s: %v", e.Service, e.Err)
	case BadAnswer:
		return fmt.Sprintf("%s gave an answer we cannot use: %v", e.Service, e.Err)
	case TimedOut:
		return fmt.Sprintf("%s did not answer in time: %v", e.Service, e.Err)
	default:
		return fmt.Sprintf("call to %s was cut off: %v", e.Service, e.Err)
	}
}

func (e *Error) Unwrap() error { return e.Err }

// Answered reports whether the service answered with this status and code, such
// as 409 and api.OutOfStock.
func (e *Error) Answered(status int, code string) bool {
	return e.Kind == Refused && e.Status == status && e.Answer.Code == code
}

// NothingDone reports whether the service itself says it is down and changed
// nothing, such as when it cannot reach its database.
func (e *Error) NothingDone() bool {
	return e.Answered(http.StatusServiceUnavailable, api.ServiceDown)
}

// MayHaveWorked reports whether the service may have done what we asked, even
// though the call failed. It is false only when we are sure it did not.
func (e *Error) MayHaveWorked() bool {
	switch e.Kind {
	case NotSent:
		return false
	case Refused:
		return e.Status >= 500 && !e.NothingDone()
	default:
		return true
	}
}

// Reply returns the status, code and message to give whoever called us.
func (e *Error) Reply() (status int, code, message string) {
	switch {
	case e.Kind == NotSent, e.NothingDone():
		return http.StatusServiceUnavailable, api.ServiceDown, "part of the shop is down; please try again later"
	case e.Kind == TimedOut:
		return http.StatusGatewayTimeout, api.ServiceSlow, "part of the shop is too slow; please try again later"
	case e.Kind == Cancelled:
		return StatusClientGone, api.ClientGone, "the request was cancelled"
	default:
		return http.StatusBadGateway, api.ServiceError, "part of the shop is not working; please try again later"
	}
}

// Do calls the service and waits at most timeout for the whole answer. It
// sends in as JSON and reads the answer into out. Then check looks at what is
// in out: if it returns an error, the call failed as a BadAnswer. All three may
// be nil. Do passes on the request ID in ctx. It never tries again by itself.
//
// It returns *Error, not error, so callers can use its methods directly. Keep
// it in a variable of that type: a nil *Error stored in an error is not nil.
func (c *Client) Do(ctx context.Context, timeout time.Duration, method, path string, in, out any, check func() error) *Error {
	start := time.Now()
	err := c.do(ctx, timeout, method, path, in, out, check)
	c.metrics.count(c.service, err, time.Since(start))
	return err
}

func (c *Client) do(ctx context.Context, timeout time.Duration, method, path string, in, out any, check func() error) *Error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return &Error{Service: c.service, Kind: NotSent, Err: err}
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return &Error{Service: c.service, Kind: NotSent, Err: err}
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(web.RequestIDHeader, web.RequestID(ctx))

	// Note whether we ever get a connection. Without one, the service cannot
	// have seen the request, whatever the error says.
	connected := false
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected = true },
	}))

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return c.broken(ctx, connected, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return c.broken(ctx, connected, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e := &Error{Service: c.service, Kind: Refused, Status: resp.StatusCode}
		// The body may not be ours, such as a plain-text 404. Then Answer
		// stays empty, and the status alone has to do.
		_ = json.Unmarshal(raw, &e.Answer)
		return e
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return &Error{Service: c.service, Kind: BadAnswer, Err: err}
		}
	}
	if check != nil {
		if err := check(); err != nil {
			return &Error{Service: c.service, Kind: BadAnswer, Err: err}
		}
	}
	return nil
}

// broken works out why there was no complete answer.
func (c *Client) broken(ctx context.Context, connected bool, err error) *Error {
	e := &Error{Service: c.service, Kind: Cut, Err: err}
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		e.Kind = Cancelled
	case !connected:
		e.Kind = NotSent
	case ctx.Err() != nil:
		e.Kind = TimedOut
	}
	return e
}
