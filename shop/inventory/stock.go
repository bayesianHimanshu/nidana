package main

import (
	"errors"
	"maps"
	"sync"
)

// startingStock is how many of each product we have when the program starts.
// catalog has the names and prices.
var startingStock = map[string]int{
	"mug":      40,
	"tshirt":   60,
	"notebook": 100,
	"poster":   25,
	"lamp":     8,
}

// The reasons stock cannot be reserved.
var (
	errUnknownProduct = errors.New("there is no such product")
	errOutOfStock     = errors.New("not enough of this product left")
	errConflict       = errors.New("this order already reserved something else, or was released")
)

// reservation is stock held for one order.
type reservation struct {
	product  string
	quantity int
	released bool
}

// stock counts what is left and remembers what is held for each order. Many
// requests use it at once, so every method holds mu from start to end. If a
// method checked the count and lowered it in two separate steps, two orders
// could both see the last item and both take it.
//
// Reservations are never forgotten, so memory grows with every order.
type stock struct {
	mu     sync.Mutex
	left   map[string]int
	orders map[string]reservation // by order ID
}

func newStock(left map[string]int) *stock {
	return &stock{left: maps.Clone(left), orders: map[string]reservation{}}
}

// reserve holds quantity of product for an order, and returns how many are
// left. Asking again for the same order changes nothing.
func (s *stock) reserve(orderID, product string, quantity int) (left int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	left, known := s.left[product]
	if !known {
		return 0, errUnknownProduct
	}
	want := reservation{product: product, quantity: quantity}
	if old, exists := s.orders[orderID]; exists {
		if old != want {
			return left, errConflict
		}
		return left, nil
	}
	if left < quantity {
		return left, errOutOfStock
	}
	s.left[product] = left - quantity
	s.orders[orderID] = want
	return left - quantity, nil
}

// release puts back what is held for an order, and returns what that was.
// Releasing twice changes nothing.
//
// If nothing is held, it remembers the release anyway. When checkout gives up
// on a slow reserve, its release can get here first. The late reserve must
// then fail, or it would hold stock for an order that does not exist.
func (s *stock) release(orderID string) reservation {
	s.mu.Lock()
	defer s.mu.Unlock()

	r := s.orders[orderID] // empty if there is none
	if r.released {
		return reservation{released: true}
	}
	if r.quantity > 0 {
		s.left[r.product] += r.quantity
	}
	r.released = true
	s.orders[orderID] = r
	return r
}
