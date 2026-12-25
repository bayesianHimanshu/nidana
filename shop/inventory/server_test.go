package main

import (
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

// newServer returns a server with 2 mugs and 1 lamp.
func newServer() *server {
	return &server{stock: newStock(map[string]int{"mug": 2, "lamp": 1}), log: slog.New(slog.DiscardHandler)}
}

// send makes a request and returns the status and, for an error, its code.
func send(s *server, method, path, body string) (status int, code string) {
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	var e api.Error
	_ = json.Unmarshal(w.Body.Bytes(), &e) // code stays empty for a success
	return w.Code, e.Code
}

func reserve(s *server, order, product string, quantity int) (status int, code string) {
	return send(s, "POST", "/reservations",
		fmt.Sprintf(`{"order_id":%q,"product_id":%q,"quantity":%d}`, order, product, quantity))
}

func TestReserveAndRelease(t *testing.T) {
	s := newServer()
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
	if s.stock.left["mug"] != 2 {
		t.Errorf("mugs left = %d, want 2", s.stock.left["mug"])
	}
}

func TestReserveTwiceForTheSameOrder(t *testing.T) {
	s := newServer()
	for range 2 {
		if status, _ := reserve(s, "a", "mug", 1); status != http.StatusCreated {
			t.Fatalf("reserve = %d, want 201", status)
		}
	}
	if s.stock.left["mug"] != 1 {
		t.Errorf("mugs left = %d, want 1", s.stock.left["mug"])
	}
	if status, code := reserve(s, "a", "lamp", 1); status != http.StatusConflict || code != api.Conflict {
		t.Errorf("same order, other product = %d %s, want 409 %s", status, code, api.Conflict)
	}
}

func TestReserveThatArrivesAfterItsRelease(t *testing.T) {
	s := newServer()
	send(s, "DELETE", "/reservations/a", "")
	if status, code := reserve(s, "a", "lamp", 1); status != http.StatusConflict || code != api.Conflict {
		t.Errorf("late reserve = %d %s, want 409 %s", status, code, api.Conflict)
	}
	if s.stock.left["lamp"] != 1 {
		t.Errorf("lamps left = %d, want 1", s.stock.left["lamp"])
	}
}

func TestReserveBadRequests(t *testing.T) {
	s := newServer()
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

func TestManyOrdersForTheLastItem(t *testing.T) {
	s := newServer()
	const orders = 50
	statuses := make([]int, orders) // each goroutine writes only its own element
	var wg sync.WaitGroup
	for i := range orders {
		wg.Go(func() { statuses[i], _ = reserve(s, fmt.Sprintf("order-%d", i), "lamp", 1) })
	}
	wg.Wait()

	count := map[int]int{}
	for _, status := range statuses {
		count[status]++
	}
	if count[http.StatusCreated] != 1 || count[http.StatusConflict] != orders-1 {
		t.Errorf("statuses = %v, want one 201 and %d 409", count, orders-1)
	}
	if s.stock.left["lamp"] != 0 {
		t.Errorf("lamps left = %d, want 0", s.stock.left["lamp"])
	}
}
