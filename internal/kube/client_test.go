package kube

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const firstToken, secondToken = "first-token.abc", "second-token.def"

// secure starts an https server and returns a client for it, and the client's token
// file, which has firstToken in it.
func secure(t *testing.T, handler http.HandlerFunc) (*Client, string) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	ca, token := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "token")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := errors.Join(os.WriteFile(ca, cert, 0o600), os.WriteFile(token, []byte(firstToken+"\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	c, err := New(srv.URL, "shop", token, ca)
	if err != nil {
		t.Fatal(err)
	}
	return c, token
}

// Kubernetes replaces the token while we run.
func TestTokenIsReadEachTime(t *testing.T) {
	var got []string
	c, file := secure(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"kind":"PodList","items":[]}`)
	})
	if _, err := c.Pods(t.Context(), "checkout"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(secondToken), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Pods(t.Context(), "checkout"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "GET Bearer "+firstToken || got[1] != "GET Bearer "+secondToken {
		t.Errorf("requests = %q", got)
	}
}

// Whatever goes wrong, neither the token nor the answer's own text is in the error.
func TestErrorsGiveNothingAway(t *testing.T) {
	echo := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"kind":"Status","message":"their text: `+r.Header.Get("Authorization")+`"}`)
		}
	}
	tests := []struct {
		name    string
		handler http.HandlerFunc
		token   string // instead of firstToken
		want    string
	}{
		{"401", echo(401), "", "401 Unauthorized: it does not accept our token"},
		{"403", echo(403), "", "403 Forbidden: we have no right"},
		{"404", echo(404), "", "404 Not Found"},
		{"500", echo(500), "", "500 Internal Server Error"},
		{"not a list", echo(200), "", "not a list of pods"},
		{"not JSON", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "their text") }, "", "not a list of pods"},
		{"a bad name", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"kind":"PodList","items":[{"metadata":{"name":"their text","creationTimestamp":"2026-01-01T00:00:00Z"}}]}`)
		}, "", "no proper name"},
		{"too big", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, strings.Repeat(" ", maxPods+1)) }, "", "bigger than"},
		{"the connection breaks", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, "", "EOF"},
		{"a token of two lines", echo(200), firstToken + "\nX-Other: 1", "does not have a token"},
		{"an empty token", echo(200), " \n", "does not have a token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, file := secure(t, tt.handler)
			if tt.token != "" {
				if err := os.WriteFile(file, []byte(tt.token), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := c.Pods(t.Context(), "checkout")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
			for _, secret := range []string{"first-token", "their text", "Bearer"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the error has %q: %v", secret, err)
				}
			}
		})
	}
}

func TestRedirectIsRefused(t *testing.T) {
	asked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer other.Close()
	c, _ := secure(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	_, err := c.Log(t.Context(), LogRequest{Pod: "a", Container: "b"})
	var status *StatusError
	if !errors.As(err, &status) || status.Code != http.StatusFound || asked {
		t.Errorf("err = %v, and the other server was asked: %v", err, asked)
	}
}

func TestPaths(t *testing.T) {
	c, err := New("http://127.0.0.1:1/", "shop", "", "")
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, time.December, 24, 15, 30, 0, 0, time.UTC)
	for got, want := range map[string]string{
		c.PodsPath("checkout"):                          "/api/v1/namespaces/shop/pods?labelSelector=app.kubernetes.io%2Fname%3Dcheckout",
		c.LogPath(LogRequest{Pod: "a", Container: "b"}): "/api/v1/namespaces/shop/pods/a/log?container=b&timestamps=true",
		c.LogPath(LogRequest{Pod: "a/../x", Container: "b&c", Previous: true, Since: since, Limit: 64}): "/api/v1/namespaces/shop/pods/a%2F..%2Fx/log" +
			"?container=b%26c&limitBytes=64&previous=true&sinceTime=2026-12-24T15%3A30%3A00Z&timestamps=true",
	} {
		if got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

func TestSlow(t *testing.T) {
	c, _ := secure(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Pods(ctx, "checkout"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
}

func TestPodsReadsStates(t *testing.T) {
	c, _ := secure(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"kind":"PodList","items":[{"metadata":{"name":"a-1","creationTimestamp":"2026-12-24T10:00:00Z"},
			"status":{"containerStatuses":[{"name":"a","restartCount":2,
				"state":{"waiting":{"reason":"CrashLoopBackOff"}},
				"lastState":{"terminated":{"startedAt":"2026-12-24T10:01:00Z","finishedAt":"2026-12-24T10:02:00Z"}}}]}}]}`)
	})
	pods, err := c.Pods(t.Context(), "a")
	if err != nil || len(pods) != 1 {
		t.Fatalf("%v: %+v", err, pods)
	}
	got, ok := pods[0].Container("a")
	if !ok || got.Restarts != 2 || got.State.Waiting.Reason != "CrashLoopBackOff" || got.State.Running != nil ||
		got.Last.Terminated.Finished.Sub(got.Last.Terminated.Started) != time.Minute {
		t.Errorf("container = %+v", got)
	}
	if _, ok := pods[0].Container("b"); ok {
		t.Error("there is no container b")
	}
}

func TestNewRejects(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][4]string{
		"no scheme":             {"127.0.0.1:8001", "shop", "", ""},
		"no namespace":          {"http://127.0.0.1:8001", "", "", ""},
		"a token over http":     {"http://127.0.0.1:8001", "shop", empty, ""},
		"no token for https":    {"https://x", "shop", "", empty},
		"no CA for https":       {"https://x", "shop", empty, ""},
		"a CA without anything": {"https://x", "shop", empty, empty},
		"a CA that is missing":  {"https://x", "shop", empty, empty + "-not"},
	} {
		if _, err := New(args[0], args[1], args[2], args[3]); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// A server whose certificate another CA signed is not Kubernetes.
func TestOtherCertificate(t *testing.T) {
	asked := false
	c, _ := secure(t, func(http.ResponseWriter, *http.Request) { asked = true })
	c.http.Transport.(*http.Transport).TLSClientConfig.RootCAs = nil // those of this machine
	if _, err := c.Pods(t.Context(), "checkout"); err == nil || asked {
		t.Errorf("err = %v, asked = %v", err, asked)
	}
}
