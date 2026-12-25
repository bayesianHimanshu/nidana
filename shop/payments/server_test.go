package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
)

func newServer() *server {
	return &server{ledger: newLedger(), log: slog.New(slog.DiscardHandler)}
}

func charge(s *server, order string, cents int64, token string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"order_id":%q,"amount_cents":%d,"payment_token":%q}`, order, cents, token)
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/charges", strings.NewReader(body)))
	return w
}

func chargeID(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var c api.Charge
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil || c.ChargeID == "" {
		t.Fatalf("answer has no charge ID: %s", w.Body)
	}
	return c.ChargeID
}

func TestChargeTheSameOrderTwice(t *testing.T) {
	s := newServer()
	first, second := charge(s, "a", 1450, "tok_ok"), charge(s, "a", 1450, "tok_ok")
	if first.Code != http.StatusCreated || second.Code != http.StatusOK {
		t.Fatalf("statuses = %d and %d, want 201 and 200", first.Code, second.Code)
	}
	if a, b := chargeID(t, first), chargeID(t, second); a != b {
		t.Errorf("charge IDs = %s and %s, want the same", a, b)
	}
	if w := charge(s, "a", 9999, "tok_ok"); w.Code != http.StatusConflict {
		t.Errorf("same order, other amount = %d, want 409", w.Code)
	}
	if len(s.ledger.charges) != 1 {
		t.Errorf("%d charges, want 1", len(s.ledger.charges))
	}
}

func TestChargeTheSameOrderManyTimesAtOnce(t *testing.T) {
	s := newServer()
	const requests = 50
	statuses := make([]int, requests) // each goroutine writes only its own element
	var wg sync.WaitGroup
	for i := range requests {
		wg.Go(func() { statuses[i] = charge(s, "a", 1450, "tok_ok").Code })
	}
	wg.Wait()

	count := map[int]int{}
	for _, status := range statuses {
		count[status]++
	}
	if count[http.StatusCreated] != 1 || count[http.StatusOK] != requests-1 {
		t.Errorf("statuses = %v, want one 201 and %d 200", count, requests-1)
	}
}

func TestDeclined(t *testing.T) {
	s := newServer()
	w := charge(s, "a", 1450, declinedToken)
	if w.Code != http.StatusPaymentRequired || !strings.Contains(w.Body.String(), api.PaymentDeclined) {
		t.Errorf("got %d %s, want 402 %s", w.Code, w.Body, api.PaymentDeclined)
	}
	if len(s.ledger.charges) != 0 {
		t.Error("a declined payment was recorded as a charge")
	}
}

func TestChargeBadRequests(t *testing.T) {
	tests := []struct {
		name, order string
		cents       int64
		token       string
	}{
		{"no order ID", "", 100, "tok_ok"},
		{"nothing to charge", "a", 0, "tok_ok"},
		{"negative amount", "a", -100, "tok_ok"},
		{"no token", "a", 100, ""},
		{"not a token", "a", 100, "0000111122223333"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if w := charge(newServer(), tt.order, tt.cents, tt.token); w.Code != http.StatusBadRequest {
				t.Errorf("got %d %s, want 400", w.Code, w.Body)
			}
		})
	}
}

func TestTokenIsNeverLogged(t *testing.T) {
	var logs bytes.Buffer
	s := &server{ledger: newLedger(), log: slog.New(slog.NewJSONHandler(&logs, nil))}
	charge(s, "a", 100, "tok_secret")
	charge(s, "b", 100, declinedToken)
	if logs.Len() == 0 || strings.Contains(logs.String(), "tok_") {
		t.Errorf("want log lines without a token, got: %s", logs.String())
	}
}
