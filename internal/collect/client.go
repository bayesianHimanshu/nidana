package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
)

// Timeout is how long we wait for one collector.
//
// The slowest a collector can be is 8 seconds: it makes up to two ServiceNow
// calls, one after the other, and each may take 4 seconds (see
// snow.DefaultTimeout). The other 2 seconds let its own "ServiceNow was too
// slow" error reach us, which says more than a timeout on our side would.
const Timeout = 10 * time.Second

// MaxBody is the most we read of one answer, in bytes. A collector reads up
// to 4 MiB from ServiceNow and adds its own fields to each record.
const MaxBody = 8 << 20 // 8 MiB

// ErrUnknownService means the service does not exist, according to every
// collector that answered and can tell.
var ErrUnknownService = errors.New("unknown service")

// Request says what to look up.
type Request struct {
	Service string // the service's name, such as "checkout"
	Since   time.Time
	Until   time.Time
}

// Client calls one collector service.
type Client struct {
	name    string
	baseURL string
	timeout time.Duration
	http    *http.Client
}

// NewClient returns a client for the collector called name at baseURL, such
// as "http://127.0.0.1:8081".
func NewClient(name, baseURL string) (*Client, error) {
	if name == "" {
		return nil, errors.New("the collector has no name")
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("collector %s: %w", name, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("collector %s: URL %q must look like http://host:port", name, baseURL)
	}
	return &Client{
		name:    name,
		baseURL: strings.TrimSuffix(baseURL, "/"),
		timeout: Timeout,
		http:    &http.Client{},
	}, nil
}

// Name returns the name of the collector this client calls.
func (c *Client) Name() string { return c.name }

// Collect asks the collector about req. An empty list means it looked and
// found nothing. It returns ErrUnknownService if the collector says there is
// no such service. The text of any other error is the reason for a gap.
func (c *Client) Collect(ctx context.Context, req Request) ([]incident.Evidence, error) {
	callCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	evidence, err := c.call(callCtx, req)
	switch {
	case err == nil:
		return evidence, nil
	case ctx.Err() != nil:
		// The caller's context ended, not only our own timeout.
		return nil, errors.New("the run was stopped before it answered")
	case errors.Is(err, context.DeadlineExceeded):
		return nil, fmt.Errorf("it did not answer within %s", c.timeout)
	}
	return nil, err
}

// call sends the request and reads the answer.
func (c *Client) call(ctx context.Context, req Request) ([]incident.Evidence, error) {
	params := url.Values{
		"service": {req.Service},
		"since":   {req.Since.UTC().Format(time.RFC3339)},
		"until":   {req.Until.UTC().Format(time.RFC3339)},
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/collect?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(httpReq)
	if err != nil {
		// Do's error repeats the whole long URL. Keep only what went wrong.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("could not reach it: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() // we only read, so a failed close loses nothing

	// Read one byte more than allowed, to notice an answer that is too big.
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	if err != nil {
		return nil, fmt.Errorf("reading its answer: %w", err)
	}
	if len(body) > MaxBody {
		return nil, fmt.Errorf("its answer is bigger than %d bytes", MaxBody)
	}
	return c.parse(resp, body, req.Service)
}

// parse turns an answer into evidence. It believes nothing it can check.
func (c *Client) parse(resp *http.Response, body []byte, service string) ([]incident.Evidence, error) {
	var answer struct {
		Collector string            `json:"collector"`
		Evidence  []json.RawMessage `json:"evidence"`
		Error     string            `json:"error"`
	}
	jsonErr := json.Unmarshal(body, &answer)

	if resp.StatusCode != http.StatusOK {
		if jsonErr != nil || answer.Collector != c.name || answer.Error == "" {
			// Not a collector's own error, so perhaps the URL is wrong. A
			// 404 like this must not be read as "unknown service".
			return nil, fmt.Errorf("status %s, and not in a collector's error format; is the URL right?", resp.Status)
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, ErrUnknownService
		}
		return nil, fmt.Errorf("status %s: %s", resp.Status, answer.Error)
	}

	if jsonErr != nil {
		return nil, fmt.Errorf("its answer is not the JSON we expect: %w", jsonErr)
	}
	if answer.Collector != c.name {
		return nil, fmt.Errorf("it calls itself %q, not %q", answer.Collector, c.name)
	}
	// "evidence": [] gives an empty slice, but a missing or null list gives nil.
	if answer.Evidence == nil {
		return nil, errors.New(`its answer has no "evidence" list`)
	}

	evidence := make([]incident.Evidence, 0, len(answer.Evidence))
	for i, raw := range answer.Evidence {
		e, err := c.parseEvidence(raw, service)
		if err != nil {
			// One bad piece means we cannot trust the rest either.
			return nil, fmt.Errorf("evidence %d of %d: %w", i+1, len(answer.Evidence), err)
		}
		evidence = append(evidence, e)
	}
	return evidence, nil
}

// parseEvidence reads and checks one piece of evidence.
func (c *Client) parseEvidence(raw json.RawMessage, service string) (incident.Evidence, error) {
	var e incident.Evidence
	if err := json.Unmarshal(raw, &e); err != nil {
		return e, fmt.Errorf("not the JSON we expect: %w", err)
	}
	if e.Collector != c.name {
		return e, fmt.Errorf("it is from collector %q, not %q", e.Collector, c.name)
	}
	if e.Fact.ServiceID != service {
		return e, fmt.Errorf("it is about service %q, not %q", e.Fact.ServiceID, service)
	}

	if err := e.Fact.Check(); err != nil {
		return e, err
	}
	switch e.Fact.Kind {
	case incident.FactOwner:
	case incident.FactState, incident.FactMetric, incident.FactLog:
		if e.Query == "" || len(e.Raw) == 0 {
			return e, errors.New("it does not say what was asked and what the source answered")
		}
	case incident.FactChange:
		// A null end means "still in progress". A missing end also decodes to
		// nil, so look at the JSON again to tell the two apart: a RawMessage
		// holds the text "null" if the field is there, and nothing if not.
		var sent struct {
			Fact struct {
				End json.RawMessage `json:"end"`
			} `json:"fact"`
		}
		if err := json.Unmarshal(raw, &sent); err != nil {
			return e, err
		}
		if len(sent.Fact.End) == 0 {
			return e, errors.New(`the change has no "end" field, so we cannot tell if it finished`)
		}
	default:
		// Left alone, a kind nobody shows would silently vanish.
		return e, fmt.Errorf("unknown kind of fact %q", e.Fact.Kind)
	}
	return e, nil
}
