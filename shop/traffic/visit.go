package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/timeout"
)

// plan is what a customer is going to do, chosen before the visit starts.
type plan struct {
	order    bool    // or only look
	product  float64 // which one in the list to order: 0 is the first, almost 1 the last
	quantity int
	declined bool // pay with a card that is declined
}

func newPlan(random *rand.Rand) plan {
	return plan{
		order:    random.IntN(5) == 0,
		product:  random.Float64(),
		quantity: 1 + random.IntN(2),
		declined: random.IntN(50) == 0,
	}
}

// ending is how a visit ended.
type ending int

const (
	onlyListed ending = iota
	listFailed
	orderPlaced
	orderDeclined
	orderOutOfStock
	orderFailed
)

// result is what a visit was like.
type result struct {
	ended   ending
	took    time.Duration
	failure string // what went wrong, for listFailed and orderFailed
}

// customer visits storefront.
type customer struct {
	baseURL string
	http    *http.Client
}

// newHTTPClient returns a client that opens a new connection for every request,
// as new customers do. Otherwise all visits would share a few connections, and
// so reach only one of storefront's pods. It also means that the client never
// sends a request again by itself, which it can do when an old connection turns
// out to be closed.
func newHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true},
		Timeout:   timeout.Customer, // for each request, with reading the answer
	}
}

// visit lists the products and may order one. It never tries anything again: a
// second order could charge the customer twice.
func (c *customer) visit(p plan) result {
	start := time.Now()
	ended, err := c.follow(p)
	r := result{ended: ended, took: time.Since(start)}
	if err != nil {
		r.failure = err.Error()
	}
	return r
}

func (c *customer) follow(p plan) (ending, error) {
	var list api.ProductList
	status, _, err := c.send(http.MethodGet, "/products", nil, &list)
	if err != nil {
		return listFailed, err
	}
	if status != http.StatusOK || len(list.Products) == 0 {
		return listFailed, fmt.Errorf("listing products: status %d, %d products", status, len(list.Products))
	}
	if !p.order {
		return onlyListed, nil
	}

	order := struct {
		ProductID    string `json:"product_id"`
		Quantity     int    `json:"quantity"`
		PaymentToken string `json:"payment_token"`
	}{
		ProductID:    list.Products[int(p.product*float64(len(list.Products)))].ID,
		Quantity:     p.quantity,
		PaymentToken: "tok_ok",
	}
	if p.declined {
		order.PaymentToken = "tok_declined"
	}
	status, code, err := c.send(http.MethodPost, "/orders", order, nil)
	switch {
	case err != nil:
		return orderFailed, err
	case status == http.StatusCreated:
		return orderPlaced, nil
	case status == http.StatusPaymentRequired && code == api.PaymentDeclined:
		return orderDeclined, nil
	case status == http.StatusConflict && code == api.OutOfStock:
		return orderOutOfStock, nil
	default:
		return orderFailed, fmt.Errorf("ordering: status %d %s", status, code)
	}
}

// send makes one request. It reads a successful answer into out, if that is not
// nil, and otherwise returns the code of the error in the answer.
//
// It has no context to cancel it: when traffic stops, it lets visits finish.
func (c *customer) send(method, path string, in, out any) (status int, code string, err error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, "", err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, c.baseURL+path, body)
	if err != nil {
		return 0, "", err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, "", err
	}

	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		if out == nil {
			return resp.StatusCode, "", nil
		}
		if err := json.Unmarshal(raw, out); err != nil {
			return 0, "", errors.New("the answer is not the JSON we expect")
		}
		return resp.StatusCode, "", nil
	}
	var e api.Error
	_ = json.Unmarshal(raw, &e) // the answer may not be ours; then code stays empty
	return resp.StatusCode, e.Code, nil
}
