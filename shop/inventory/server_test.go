package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/database"
	"github.com/bayesianHimanshu/nidana/shop/internal/database/dbtest"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

// long is a limit that no test should reach.
const long = 30 * time.Second

// newServer returns a server with 2 mugs and 1 lamp, in a database of its own.
func newServer(t *testing.T) *server {
	t.Helper()
	config := dbtest.New(t)
	s := openServer(t, config, long, slog.New(slog.DiscardHandler))
	s.db.Prepare(t.Context(), s.log, schema)
	setStock(t, config, map[string]int{"mug": 2, "lamp": 1})
	return s
}

// openServer returns a server with its own connections, like a second pod.
func openServer(t *testing.T, config *pgxpool.Config, limit time.Duration, log *slog.Logger) *server {
	t.Helper()
	m := metrics.New()
	db, err := database.Open(config, limit, m.Registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return &server{db: db, stock: &stock{db: db}, metrics: m, log: log}
}

func setStock(t *testing.T, config *pgxpool.Config, stock map[string]int) {
	t.Helper()
	conn := dbtest.Connect(t, config)
	for product, n := range stock {
		if _, err := conn.Exec(t.Context(), "UPDATE stock SET remaining = $2 WHERE product_id = $1", product, n); err != nil {
			t.Fatal(err)
		}
	}
}

func wantLeft(t *testing.T, s *server, product string, want int) {
	t.Helper()
	var got int
	err := s.db.InTx(t.Context(), func(ctx context.Context, tx pgx.Tx) (err error) {
		got, err = remaining(ctx, tx, product)
		return err
	})
	if err != nil || got != want {
		t.Errorf("%s left = %d, %v; want %d", product, got, err, want)
	}
}

// send makes a request and returns the status and, for an error, its code.
func send(s *server, method, path, body string) (status int, code string) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(web.RequestIDHeader, "R1")
	s.routes().ServeHTTP(w, r)
	var e api.Error
	_ = json.Unmarshal(w.Body.Bytes(), &e) // code stays empty for a success
	return w.Code, e.Code
}

func reserve(s *server, order, product string, quantity int) (status int, code string) {
	return send(s, "POST", "/reservations",
		fmt.Sprintf(`{"order_id":%q,"product_id":%q,"quantity":%d}`, order, product, quantity))
}

func TestReserveAndRelease(t *testing.T) {
	s := newServer(t)
	if status, _ := reserve(s, "a", "mug", 2); status != http.StatusCreated {
		t.Fatalf("reserving 2 of 2 = %d, want 201", status)
	}
	if status, code := reserve(s, "b", "mug", 1); status != http.StatusConflict || code != api.OutOfStock {
		t.Fatalf("reserving with none left = %d %s, want 409 %s", status, code, api.OutOfStock)
	}
	for range 2 { // the second release must not add stock that never existed
		if status, _ := send(s, "DELETE", "/reservations/a", ""); status != http.StatusNoContent {
			t.Fatalf("release = %d, want 204", status)
		}
	}
	wantLeft(t, s, "mug", 2)
}

func TestReserveTwiceForTheSameOrder(t *testing.T) {
	s := newServer(t)
	for range 2 {
		if status, _ := reserve(s, "a", "mug", 1); status != http.StatusCreated {
			t.Fatalf("reserve = %d, want 201", status)
		}
	}
	wantLeft(t, s, "mug", 1)
	if status, code := reserve(s, "a", "lamp", 1); status != http.StatusConflict || code != api.Conflict {
		t.Errorf("same order, other product = %d %s, want 409 %s", status, code, api.Conflict)
	}
}

func TestReserveThatArrivesAfterItsRelease(t *testing.T) {
	s := newServer(t)
	send(s, "DELETE", "/reservations/a", "")
	if status, code := reserve(s, "a", "lamp", 1); status != http.StatusConflict || code != api.Conflict {
		t.Errorf("late reserve = %d %s, want 409 %s", status, code, api.Conflict)
	}
	wantLeft(t, s, "lamp", 1)
}

func TestReserveBadRequests(t *testing.T) {
	s := newServer(t)
	if status, code := reserve(s, "a", "car", 1); status != http.StatusNotFound || code != api.UnknownProduct {
		t.Errorf("unknown product = %d %s, want 404 %s", status, code, api.UnknownProduct)
	}
	for _, quantity := range []int{0, -1, api.MaxQuantity + 1} {
		if status, _ := reserve(s, "a", "mug", quantity); status != http.StatusBadRequest {
			t.Errorf("quantity %d = %d, want 400", quantity, status)
		}
	}
	if status, _ := reserve(s, "", "mug", 1); status != http.StatusBadRequest {
		t.Errorf("no order ID = %d, want 400", status)
	}
}

// Two servers with their own connections stand for two pods.
func TestManyOrdersForTheLastItemInTwoPods(t *testing.T) {
	config := dbtest.New(t)
	log := slog.New(slog.DiscardHandler)
	pods := []*server{openServer(t, config, long, log), openServer(t, config, long, log)}
	pods[0].db.Prepare(t.Context(), log, schema)
	setStock(t, config, map[string]int{"lamp": 1})

	const orders = 50
	statuses := make([]int, orders) // each goroutine writes only its own element
	var wg sync.WaitGroup
	for i := range orders {
		wg.Go(func() { statuses[i], _ = reserve(pods[i%2], fmt.Sprintf("order-%d", i), "lamp", 1) })
	}
	wg.Wait()

	count := map[int]int{}
	for _, status := range statuses {
		count[status]++
	}
	if count[http.StatusCreated] != 1 || count[http.StatusConflict] != orders-1 {
		t.Errorf("statuses = %v, want one 201 and %d 409", count, orders-1)
	}
	wantLeft(t, pods[0], "lamp", 0)
}

// Many reserves and releases of the same few orders and products, at once and
// in two pods. A deadlock would show up as a failed request. At the end every
// order is released, so all the stock must be back.
func TestReservesAndReleasesAtOnce(t *testing.T) {
	config := dbtest.New(t)
	log := slog.New(slog.DiscardHandler)
	pods := []*server{openServer(t, config, long, log), openServer(t, config, long, log)}
	pods[0].db.Prepare(t.Context(), log, schema)
	setStock(t, config, map[string]int{"mug": 5, "lamp": 5})

	var wg sync.WaitGroup
	for i := range 20 { // every order is worked on by 4 goroutines
		wg.Go(func() {
			for order := range 50 {
				id, product := fmt.Sprintf("order-%d", order), []string{"mug", "lamp"}[order%2]
				if i%4 == 3 {
					if status, _ := send(pods[i%2], "DELETE", "/reservations/"+id, ""); status != http.StatusNoContent {
						t.Errorf("release = %d, want 204", status)
					}
				} else if status, code := reserve(pods[i%2], id, product, 1+order%3); status != http.StatusCreated && status != http.StatusConflict {
					t.Errorf("reserve = %d %s, want 201 or 409", status, code)
				}
			}
		})
	}
	wg.Wait()
	for order := range 50 {
		send(pods[0], "DELETE", fmt.Sprintf("/reservations/order-%d", order), "")
	}
	wantLeft(t, pods[0], "mug", 5)
	wantLeft(t, pods[0], "lamp", 5)
}

func TestRestartKeepsTheStock(t *testing.T) {
	s := newServer(t)
	reserve(s, "a", "mug", 2)
	s.db.Prepare(t.Context(), s.log, schema) // what a restart does
	wantLeft(t, s, "mug", 0)
	if status, _ := reserve(s, "a", "mug", 2); status != http.StatusCreated {
		t.Errorf("the same order after a restart = %d, want 201", status)
	}
}

// Even if a query were wrong, the database must refuse this.
func TestStockCannotGoBelowZero(t *testing.T) {
	config := dbtest.New(t)
	s := openServer(t, config, long, slog.New(slog.DiscardHandler))
	s.db.Prepare(t.Context(), s.log, schema)
	_, err := dbtest.Connect(t, config).Exec(t.Context(), "UPDATE stock SET remaining = -1")
	if err == nil || !strings.Contains(err.Error(), "check constraint") {
		t.Errorf("got %v, want a broken check constraint", err)
	}
}

func TestDatabaseDown(t *testing.T) {
	var logs bytes.Buffer
	s := openServer(t, dbtest.Down(t, dbtest.Server(t)), long, slog.New(slog.NewJSONHandler(&logs, nil)))
	if status, code := reserve(s, "a", "mug", 1); status != http.StatusServiceUnavailable || code != api.ServiceDown {
		t.Errorf("reserve = %d %s, want 503 %s", status, code, api.ServiceDown)
	}
	if status, code := send(s, "DELETE", "/reservations/a", ""); status != http.StatusServiceUnavailable || code != api.ServiceDown {
		t.Errorf("release = %d %s, want 503 %s", status, code, api.ServiceDown)
	}
	wantFailureLogged(t, &logs, database.CannotConnect)

	// Restarting inventory would not help, so it stays healthy.
	if status, _ := send(s, "GET", "/healthz", ""); status != http.StatusOK {
		t.Errorf("GET /healthz = %d, want 200", status)
	}
	if status, _ := send(s, "GET", "/readyz", ""); status != http.StatusServiceUnavailable {
		t.Errorf("GET /readyz before the schema is applied = %d, want 503", status)
	}
}

func TestNotKnownIfReserved(t *testing.T) {
	config := dbtest.New(t)
	var logs bytes.Buffer
	s := openServer(t, config, long, slog.New(slog.NewJSONHandler(&logs, nil)))
	s.db.Prepare(t.Context(), s.log, schema)
	dbtest.DropConnectionAtCommit(t, config, "reservations")
	if status, code := reserve(s, "a", "mug", 1); status != http.StatusInternalServerError || code != api.ServiceError {
		t.Errorf("got %d %s, want 500 %s", status, code, api.ServiceError)
	}
	wantFailureLogged(t, &logs, database.CommitUnclear)
}

// wantFailureLogged checks the log for an ERROR that says how the database
// failed, for the request that send makes.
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
