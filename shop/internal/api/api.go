// Package api holds the JSON messages the shop's services send each other, so
// that both sides of a call always agree on them.
//
// Every amount of money is a whole number of cents. Floats cannot hold most
// prices exactly.
package api

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Limits on one order. They also keep quantity times price far from the
// largest number an int64 can hold.
const (
	MaxQuantity   = 100
	MaxPriceCents = 100_000_000
)

// Codes that say what went wrong. They are in Error.Code.
const (
	BadRequest      = "bad_request"
	UnknownProduct  = "unknown_product"
	OutOfStock      = "out_of_stock"
	Conflict        = "conflict" // the same order ID was used before, for something else
	PaymentDeclined = "payment_declined"
	PaymentUnknown  = "payment_unknown" // no order, but the customer may have been charged
	OrderUnknown    = "order_unknown"   // the order may or may not have been placed
	ServiceDown     = "service_down"    // with 503, a promise: what you asked for was not done
	ServiceSlow     = "service_slow"
	ServiceError    = "service_error" // a service gave an answer we did not expect
	ClientGone      = "client_gone"
)

// Error is the body of every answer that is not a success.
type Error struct {
	Code    string `json:"error"`
	Message string `json:"message"`
}

// Product is something the shop sells.
type Product struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	PriceCents int64  `json:"price_cents"`
}

// ProductList is what GET /products answers.
type ProductList struct {
	Products []Product `json:"products"`
}

// OrderRequest asks checkout to place an order.
type OrderRequest struct {
	ProductID      string `json:"product_id"`
	Quantity       int    `json:"quantity"`
	UnitPriceCents int64  `json:"unit_price_cents"`
	PaymentToken   string `json:"payment_token"`
}

// Order is an order that has been placed.
type Order struct {
	OrderID    string `json:"order_id"`
	ProductID  string `json:"product_id"`
	Quantity   int    `json:"quantity"`
	TotalCents int64  `json:"total_cents"`
}

// ReserveRequest asks inventory to hold stock for an order.
type ReserveRequest struct {
	OrderID   string `json:"order_id"`
	ProductID string `json:"product_id"`
	Quantity  int    `json:"quantity"`
}

// ChargeRequest asks payments to charge an order.
type ChargeRequest struct {
	OrderID      string `json:"order_id"`
	AmountCents  int64  `json:"amount_cents"`
	PaymentToken string `json:"payment_token"`
}

// Charge is money taken for an order.
type Charge struct {
	ChargeID    string `json:"charge_id"`
	OrderID     string `json:"order_id"`
	AmountCents int64  `json:"amount_cents"`
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// CheckID returns an error unless id is 1 to 64 letters, digits, "-" or "_".
// field is the name to use in the error.
func CheckID(field, id string) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("%s must be 1 to 64 letters, digits, - or _", field)
	}
	return nil
}

// CheckQuantity returns an error if n is not a quantity one order may have.
func CheckQuantity(n int) error {
	if n < 1 || n > MaxQuantity {
		return fmt.Errorf("quantity must be from 1 to %d", MaxQuantity)
	}
	return nil
}

// CheckToken returns an error unless token looks like one of our made-up
// payment tokens. The error never repeats the value: someone may have sent a
// real card number by mistake, and it must not end up in a log.
func CheckToken(token string) error {
	if !strings.HasPrefix(token, "tok_") || !idPattern.MatchString(token) {
		return errors.New("payment_token must be a payment token, which starts with tok_")
	}
	return nil
}
