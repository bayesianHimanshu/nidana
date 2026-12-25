// Package web holds what the shop's services need to answer requests: reading
// and writing JSON, health checks and request IDs.
package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
)

// maxBody is the largest request body we read. Orders are far smaller.
const maxBody = 64 << 10

// ReadJSON reads the request body into v. It refuses fields v does not have,
// so a customer who sends a price is told, instead of being quietly ignored.
func ReadJSON(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("cannot read the JSON body: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("the body must be a single JSON object")
	}
	return nil
}

// WriteJSON sends v as the answer.
func WriteJSON(w http.ResponseWriter, log *slog.Logger, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// The status is already sent, so all we can do is log it.
		log.Warn("writing response", "error", err)
	}
}

// WriteError sends an error as the answer. code is one of the codes in api.
func WriteError(w http.ResponseWriter, log *slog.Logger, status int, code, message string) {
	WriteJSON(w, log, status, api.Error{Code: code, Message: message})
}

// Health says this program is up. It does not ask the services this one calls:
// if one of those is down, restarting this one would not help.
func Health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintln(w, "ok") // nothing useful to do if the client has gone
}
