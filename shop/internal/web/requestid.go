package web

import (
	"context"
	"crypto/rand"
	"net/http"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
)

// RequestIDHeader carries the request ID from service to service, and back to
// the customer. internal/serve logs it for every response that has it.
const RequestIDHeader = "X-Request-ID"

// contextKey is a type of our own, so our key in a context cannot clash with
// one from another package.
type contextKey struct{}

// RequestID returns the ID of the request ctx belongs to, or "".
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(contextKey{}).(string)
	return id
}

// NewRequestID gives every request a new ID. Only storefront uses it. It
// ignores an ID sent by the customer, who could send the same one every time.
func NewRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveWithID(next, w, r, rand.Text())
	})
}

// KeepRequestID uses the ID the calling service sent, so that one order has the
// same ID in every log. It makes a new one if there is none, such as when
// someone calls the service by hand.
func KeepRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(RequestIDHeader)
		if api.CheckID("request ID", id) != nil {
			id = rand.Text()
		}
		serveWithID(next, w, r, id)
	})
}

func serveWithID(next http.Handler, w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set(RequestIDHeader, id)
	next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), contextKey{}, id)))
}
