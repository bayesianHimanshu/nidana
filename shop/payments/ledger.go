package main

import (
	"crypto/rand"
	"errors"
	"sync"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
)

// declinedToken is a payment token that is always declined.
const declinedToken = "tok_declined"

// The reasons a charge can fail.
var (
	errDeclined = errors.New("the payment was declined")
	errConflict = errors.New("this order was already charged a different amount")
)

// ledger remembers every charge, so that no order is charged twice. Many
// requests use it at once; mu makes them take turns.
//
// Charges are never forgotten, so memory grows with every order.
type ledger struct {
	mu      sync.Mutex
	charges map[string]api.Charge // by order ID
}

func newLedger() *ledger {
	return &ledger{charges: map[string]api.Charge{}}
}

// charge takes amount for an order. If the order was already charged, it
// returns that charge and isNew is false.
func (l *ledger) charge(orderID string, amount int64, token string) (c api.Charge, isNew bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if old, exists := l.charges[orderID]; exists {
		if old.AmountCents != amount {
			return api.Charge{}, false, errConflict
		}
		return old, false, nil
	}
	if token == declinedToken {
		return api.Charge{}, false, errDeclined
	}
	c = api.Charge{ChargeID: "ch_" + rand.Text(), OrderID: orderID, AmountCents: amount}
	l.charges[orderID] = c
	return c, true, nil
}
