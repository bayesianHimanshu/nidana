// Package kube is a small read-only client for the Kubernetes API. It only ever
// sends GET requests, and only to two places: the list of the pods of one service,
// and the log of one container.
//
// It never puts an answer's own error text into an error: that text comes from
// other programs, and ours can end up in a brief. The same goes for the token.
package kube

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// maxPods is the most we read of a list of pods, in bytes. One pod is about 10 KB.
const maxPods = 4 << 20 // 4 MiB

// Client asks one Kubernetes API.
type Client struct {
	baseURL   string
	namespace string
	tokenFile string // empty if there is no token to send
	http      *http.Client
}

// New returns a client for the pods in namespace. baseURL is one of these:
//
//   - https://..., for a program in the cluster. Then tokenFile and caFile name the
//     files that Kubernetes puts into its container.
//   - http://..., for "kubectl proxy" on this machine, which adds the rights of
//     whoever started it. Then there must be no tokenFile: over http, anyone on the
//     way could read the token.
func New(baseURL, namespace, tokenFile, caFile string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("the URL of Kubernetes: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("the URL of Kubernetes, %q, must look like https://host:port", baseURL)
	}
	if namespace == "" {
		return nil, errors.New("no namespace is given")
	}
	isSafe := u.Scheme == "https"
	if isSafe != (tokenFile != "") || isSafe != (caFile != "") {
		return nil, errors.New("a token and a CA are needed for an https URL of Kubernetes, and refused for an http one")
	}

	// A new Transport, unlike the default one, never uses a proxy from the
	// environment.
	transport := &http.Transport{MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute}
	if isSafe {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("reading the CA of Kubernetes: %w", err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("there is no certificate in %s", caFile)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &Client{
		baseURL: strings.TrimSuffix(baseURL, "/"), namespace: namespace, tokenFile: tokenFile,
		http: &http.Client{
			Transport: transport,
			// Do not follow a redirect, which could take the token somewhere else. It
			// is then an answer with a status other than 200, which is an error.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// StatusError is an answer with a status other than 200.
type StatusError struct{ Code int }

func (e *StatusError) Error() string {
	text := fmt.Sprintf("Kubernetes answered %d %s", e.Code, http.StatusText(e.Code))
	switch e.Code {
	case http.StatusUnauthorized:
		text += ": it does not accept our token"
	case http.StatusForbidden:
		text += ": we have no right to read this"
	}
	return text
}

// PodsPath returns the path and the parameters that Pods asks for. It can be shown:
// there is no secret in it.
func (c *Client) PodsPath(service string) string {
	params := url.Values{"labelSelector": {"app.kubernetes.io/name=" + service}}
	return "/api/v1/namespaces/" + url.PathEscape(c.namespace) + "/pods?" + params.Encode()
}

// Pods returns the pods that a service has now. An empty list means that Kubernetes
// looked and there are none, or that there is no such service: it cannot tell.
//
// If there was no answer in time, errors.Is(err, context.DeadlineExceeded) is true.
func (c *Client) Pods(ctx context.Context, service string) ([]Pod, error) {
	body, err := c.get(ctx, c.PodsPath(service))
	if err != nil {
		return nil, fmt.Errorf("asking Kubernetes for the pods of %s: %w", service, err)
	}
	defer func() { _ = body.Close() }() // we only read, so a failed close loses nothing

	// Read one byte more than allowed, to notice an answer that is too big.
	raw, err := io.ReadAll(io.LimitReader(body, maxPods+1))
	if err != nil {
		return nil, fmt.Errorf("reading the pods of %s: %w", service, err)
	}
	if len(raw) > maxPods {
		return nil, fmt.Errorf("the list of the pods of %s is bigger than %d bytes", service, maxPods)
	}
	var list struct {
		Kind  string `json:"kind"`
		Items []Pod  `json:"items"`
	}
	// The error is not repeated, because it can have a piece of the answer in it.
	if err := json.Unmarshal(raw, &list); err != nil || list.Kind != "PodList" {
		return nil, fmt.Errorf("what Kubernetes sent for the pods of %s is not a list of pods", service)
	}
	for _, p := range list.Items {
		if !podName.MatchString(p.Metadata.Name) || p.Metadata.Created.IsZero() {
			return nil, fmt.Errorf("one of the pods of %s has no proper name or no time", service)
		}
	}
	return list.Items, nil
}

// LogRequest names the log of one container.
type LogRequest struct {
	Pod, Container string
	Previous       bool      // the container that ran before the present one
	Since          time.Time // if it is not zero, only lines from then on
	// Limit is the most bytes to send, or 0. Kubernetes starts with the oldest
	// line, so what is cut off is the newest, perhaps in the middle of a line.
	Limit int
}

// LogPath returns the path and the parameters that Log asks for.
func (c *Client) LogPath(r LogRequest) string {
	// With timestamps, each line starts with the time at which the node got it.
	params := url.Values{"container": {r.Container}, "timestamps": {"true"}}
	if r.Previous {
		params.Set("previous", "true")
	}
	if !r.Since.IsZero() {
		params.Set("sinceTime", r.Since.UTC().Format(time.RFC3339))
	}
	if r.Limit > 0 {
		params.Set("limitBytes", fmt.Sprint(r.Limit))
	}
	return "/api/v1/namespaces/" + url.PathEscape(c.namespace) + "/pods/" + url.PathEscape(r.Pod) + "/log?" + params.Encode()
}

// Log returns the log as a stream of lines, oldest first. The caller must close it.
// It ends when ctx does.
func (c *Client) Log(ctx context.Context, r LogRequest) (io.ReadCloser, error) {
	body, err := c.get(ctx, c.LogPath(r))
	if err != nil {
		return nil, fmt.Errorf("asking Kubernetes for the log of %s: %w", r.Pod, err)
	}
	return body, nil
}

// get sends one request and returns the body of a 200.
func (c *Client) get(ctx context.Context, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	if c.tokenFile != "" {
		token, err := c.token()
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// Do's error repeats the whole long URL. Keep only what went wrong.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, &StatusError{Code: resp.StatusCode}
	}
	return resp.Body, nil
}

// token reads the token. Kubernetes replaces the file about once an hour, so it is
// read again for each request.
func (c *Client) token() (string, error) {
	raw, err := os.ReadFile(c.tokenFile)
	if err != nil {
		return "", fmt.Errorf("reading our token: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	// A line break or the like cannot go into a header. This error, unlike one from
	// further down, certainly does not repeat the token.
	if token == "" || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", errors.New("the file with our token does not have a token in it")
	}
	return token, nil
}
