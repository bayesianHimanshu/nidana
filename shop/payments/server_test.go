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
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/database"
	"github.com/bayesianHimanshu/nidana/shop/internal/database/dbtest"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

// long is a limit that no test should reach.
const long = 30 * time.Second

// newServer returns a server with a database of its own.
func newServer(t *testing.T, log *slog.Logger) (*server, *pgxpool.Config) {
	t.Helper()
	config := dbtest.New(t)
	s := openServer(t, config, log)
	s.db.Prepare(t.Context(), log, schema)
	return s, config
}

// openServer returns a server with its own connections, like a second pod.
func openServer(t *testing.T, config *pgxpool.Config, log *slog.Logger) *server {
	t.Helper()
	m := metrics.New()
	db, err := database.Open(config, long, m.Registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return &server{db: db, ledger: &ledger{db: db}, metrics: m, log: log}
}

func noLog() *slog.Logger { return slog.New(slog.DiscardHandler) }

func wantCharges(t *testing.T, config *pgxpool.Config, want int) {
	t.Helper()
	var got int
	err := dbtest.Connect(t, config).QueryRow(t.Context(), "SELECT count(*) FROM charges").Scan(&got)
	if err != nil || got != want {
		t.Errorf("%d charges, %v; want %d", got, err, want)
	}
}

func charge(s *server, order string, cents int64, token string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"order_id":%q,"amount_cents":%d,"payment_token":%q}`, order, cents, token)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/charges", strings.NewReader(body))
	r.Header.Set(web.RequestIDHeader, "R1")
	s.routes().ServeHTTP(w, r)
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
	s, config := newServer(t, noLog())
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
	if w := charge(s, "a", 1450, declinedToken); w.Code != http.StatusOK {
		t.Errorf("same order, now a declined token = %d, want 200: it is charged already", w.Code)
	}
	wantCharges(t, config, 1)
}

// Two servers with their own connections stand for two pods.
func TestChargeTheSameOrderManyTimesAtOnceInTwoPods(t *testing.T) {
	first, config := newServer(t, noLog())
	pods := []*server{first, openServer(t, config, noLog())}
	const requests = 50
	statuses := make([]int, requests) // each goroutine writes only its own element
	var wg sync.WaitGroup
	for i := range requests {
		wg.Go(func() { statuses[i] = charge(pods[i%2], "a", 1450, "tok_ok").Code })
	}
	wg.Wait()

	count := map[int]int{}
	for _, status := range statuses {
		count[status]++
	}
	if count[http.StatusCreated] != 1 || count[http.StatusOK] != requests-1 {
		t.Errorf("statuses = %v, want one 201 and %d 200", count, requests-1)
	}
	wantCharges(t, config, 1)
}

func TestDeclined(t *testing.T) {
	s, config := newServer(t, noLog())
	w := charge(s, "a", 1450, declinedToken)
	if w.Code != http.StatusPaymentRequired || !strings.Contains(w.Body.String(), api.PaymentDeclined) {
		t.Errorf("got %d %s, want 402 %s", w.Code, w.Body, api.PaymentDeclined)
	}
	wantCharges(t, config, 0)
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
	s, config := newServer(t, noLog())
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if w := charge(s, tt.order, tt.cents, tt.token); w.Code != http.StatusBadRequest {
				t.Errorf("got %d %s, want 400", w.Code, w.Body)
			}
		})
	}
	wantCharges(t, config, 0)
}

func TestTokenIsNeverLogged(t *testing.T) {
	var logs bytes.Buffer
	s, config := newServer(t, slog.New(slog.NewJSONHandler(&logs, nil)))
	charge(s, "a", 100, "tok_secret")
	charge(s, "b", 100, declinedToken)
	dbtest.DropConnectionAtCommit(t, config, "charges")
	charge(s, "c", 100, "tok_secret")
	if logs.Len() == 0 || strings.Contains(logs.String(), "tok_") {
		t.Errorf("want log lines without a token, got: %s", logs.String())
	}
}

// checkout relies on the difference between these two answers.
func TestDatabaseFails(t *testing.T) {
	t.Run("certainly not charged", func(t *testing.T) {
		var logs bytes.Buffer
		s := openServer(t, dbtest.Down(t, dbtest.Server(t)), slog.New(slog.NewJSONHandler(&logs, nil)))
		wantAnswer(t, charge(s, "a", 1450, "tok_ok"), http.StatusServiceUnavailable, api.ServiceDown)
		wantFailureLogged(t, &logs, database.CannotConnect)
	})
	t.Run("connection lost during the commit", func(t *testing.T) {
		var logs bytes.Buffer
		s, config := newServer(t, slog.New(slog.NewJSONHandler(&logs, nil)))
		dbtest.DropConnectionAtCommit(t, config, "charges")
		wantAnswer(t, charge(s, "a", 1450, "tok_ok"), http.StatusInternalServerError, api.PaymentUnknown)
		wantFailureLogged(t, &logs, database.CommitUnclear)
	})
}

func wantAnswer(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var e api.Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || w.Code != status || e.Code != code {
		t.Errorf("got %d %s, want %d %s", w.Code, w.Body, status, code)
	}
}

// wantFailureLogged checks the log for an ERROR that says how the database
// failed, for the request that charge makes.
func wantFailureLogged(t *testing.T, logs *bytes.Buffer, how database.How) {
	t.Helper()
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, `"level":"ERROR"`) && strings.Contains(line, `"request_id":"R1"`) &&
			strings.Contains(line, fmt.Sprintf(`"how":%q`, how)) {
			return
		}
	}
	t.Errorf("want an ERROR with request ID R1 and how %q, got:\n%s", how, logs)
}
