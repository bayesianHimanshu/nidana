package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadJSON(t *testing.T) {
	tests := []struct {
		name, body string
		ok         bool
	}{
		{"good", `{"name":"mug"}`, true},
		{"unknown field", `{"name":"mug","price_cents":1}`, false},
		{"not JSON", `name=mug`, false},
		{"empty", ``, false},
		{"two objects", `{"name":"mug"}{"name":"lamp"}`, false},
		{"too large", `{"name":"` + strings.Repeat("a", maxBody) + `"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var v struct {
				Name string `json:"name"`
			}
			r := httptest.NewRequest("POST", "/", strings.NewReader(tt.body))
			if err := ReadJSON(httptest.NewRecorder(), r, &v); (err == nil) != tt.ok {
				t.Errorf("ReadJSON = %v, want ok = %v", err, tt.ok)
			}
		})
	}
}

func TestRequestID(t *testing.T) {
	tests := []struct {
		name       string
		middleware func(http.Handler) http.Handler
		sent       string
		kept       bool
	}{
		{"storefront ignores the customer's ID", NewRequestID, "abc", false},
		{"other services keep the ID", KeepRequestID, "abc", true},
		{"no ID", KeepRequestID, "", false},
		{"ID that is not safe to log", KeepRequestID, "a b", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var inside string
			h := tt.middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				inside = RequestID(r.Context())
			}))
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set(RequestIDHeader, tt.sent)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			if inside == "" || w.Header().Get(RequestIDHeader) != inside {
				t.Errorf("ID in the context = %q, in the response = %q; want the same, not empty", inside, w.Header().Get(RequestIDHeader))
			}
			if kept := inside == tt.sent; kept != tt.kept {
				t.Errorf("sent %q, got %q; want kept = %v", tt.sent, inside, tt.kept)
			}
		})
	}
}
