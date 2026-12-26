package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/call"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

// server places orders. It does not keep them: the log is the only record.
type server struct {
	inventory *call.Client
	payments  *call.Client

	// How long to wait for each call. Tests use shorter ones.
	reserveTimeout, chargeTimeout, releaseTimeout time.Duration

	metrics *metrics.Service
	orders  *prometheus.CounterVec // from newOrderCounter
	log     *slog.Logger
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /orders", s.handleOrder)
	mux.HandleFunc("GET /healthz", web.Health)
	mux.Handle("GET /metrics", s.metrics.Handler())
	return web.KeepRequestID(s.metrics.CountRequests(mux))
}

func (s *server) handleOrder(w http.ResponseWriter, r *http.Request) {
	ended := s.order(w, r)
	s.orders.WithLabelValues(string(ended)).Inc()
}

// order reads an order, places it if it can, and answers.
func (s *server) order(w http.ResponseWriter, r *http.Request) outcome {
	var req api.OrderRequest
	err := web.ReadJSON(w, r, &req)
	if err == nil {
		err = checkOrder(req)
	}
	if err != nil {
		web.WriteError(w, s.log, http.StatusBadRequest, api.BadRequest, err.Error())
		return invalid
	}

	order := api.Order{
		OrderID:    "ord_" + rand.Text(),
		ProductID:  req.ProductID,
		Quantity:   req.Quantity,
		TotalCents: int64(req.Quantity) * req.UnitPriceCents,
	}
	log := s.log.With("request_id", web.RequestID(r.Context()), "order_id", order.OrderID)
	return s.placeOrder(r.Context(), w, log, order, req.PaymentToken)
}

// placeOrder reserves the stock, charges the customer and answers. ctx is
// cancelled if the customer disconnects. It returns how the order ended.
func (s *server) placeOrder(ctx context.Context, w http.ResponseWriter, log *slog.Logger, order api.Order, token string) outcome {
	if err := s.reserve(ctx, order); err != nil {
		log.Warn("order not placed: could not reserve stock", "error", err)
		if err.MayHaveWorked() {
			s.release(ctx, log, order.OrderID)
		}
		if err.Answered(http.StatusConflict, api.OutOfStock) {
			web.WriteError(w, log, http.StatusConflict, api.OutOfStock, "not enough of this product left")
			return outOfStock
		}
		status, code, message := err.Reply()
		web.WriteError(w, log, status, code, message)
		if err.Kind == call.Cancelled {
			return customerLeft
		}
		return failed
	}

	// The last moment to stop without any doubt about the money.
	if ctx.Err() != nil {
		log.Warn("order not placed: the customer left before the charge")
		s.release(ctx, log, order.OrderID)
		web.WriteError(w, log, call.StatusClientGone, api.ClientGone, "the request was cancelled")
		return customerLeft
	}

	err := s.charge(ctx, order, token)
	if err == nil {
		log.Info("order placed", "product_id", order.ProductID, "quantity", order.Quantity, "total_cents", order.TotalCents)
		web.WriteJSON(w, log, http.StatusCreated, order)
		return placed
	}

	ended := failed
	status, code, message := err.Reply()
	switch {
	case err.Answered(http.StatusPaymentRequired, api.PaymentDeclined):
		ended = declined
		log.Warn("order not placed: payment declined")
		status, code, message = http.StatusPaymentRequired, api.PaymentDeclined, "the payment was declined"
	case err.MayHaveWorked():
		// The customer may have paid for an order that does not exist. Someone
		// has to look the order ID up in payments, and refund it if so.
		ended = chargeUnknown
		log.Error("order not placed: charge outcome unknown", "amount_cents", order.TotalCents, "error", err)
		code, message = api.PaymentUnknown, "the order was not placed, but we do not know if the payment went through"
	default:
		log.Warn("order not placed: not charged", "error", err)
	}
	s.release(ctx, log, order.OrderID)
	web.WriteError(w, log, status, code, message)
	return ended
}

// reserve asks inventory to hold the stock. It stops if the customer leaves.
func (s *server) reserve(ctx context.Context, order api.Order) *call.Error {
	return s.inventory.Do(ctx, s.reserveTimeout, http.MethodPost, "/reservations",
		api.ReserveRequest{OrderID: order.OrderID, ProductID: order.ProductID, Quantity: order.Quantity}, nil, nil)
}

// charge asks payments to take the money. Once started, it goes on even if the
// customer leaves: stopping halfway would leave us not knowing whether they
// paid. WithoutCancel keeps the values in ctx, such as the request ID, but not
// its cancellation.
func (s *server) charge(ctx context.Context, order api.Order, token string) *call.Error {
	var charge api.Charge
	return s.payments.Do(context.WithoutCancel(ctx), s.chargeTimeout, http.MethodPost, "/charges",
		api.ChargeRequest{OrderID: order.OrderID, AmountCents: order.TotalCents, PaymentToken: token}, &charge,
		func() error {
			if charge.OrderID != order.OrderID || charge.AmountCents != order.TotalCents {
				return errors.New("it is for another order or amount")
			}
			return nil
		})
}

// release gives the stock back, even if the customer has left. If it fails,
// the stock stays held for an order that does not exist, so that is an error
// someone has to look at.
func (s *server) release(ctx context.Context, log *slog.Logger, orderID string) {
	err := s.inventory.Do(context.WithoutCancel(ctx), s.releaseTimeout, http.MethodDelete, "/reservations/"+orderID, nil, nil, nil)
	if err != nil {
		log.Error("stock not released", "error", err)
	}
}

func checkOrder(req api.OrderRequest) error {
	var priceErr error
	if req.UnitPriceCents < 1 || req.UnitPriceCents > api.MaxPriceCents {
		priceErr = fmt.Errorf("unit_price_cents must be from 1 to %d", api.MaxPriceCents)
	}
	// errors.Join returns nil if every check does.
	return errors.Join(
		api.CheckID("product_id", req.ProductID),
		api.CheckQuantity(req.Quantity),
		api.CheckToken(req.PaymentToken),
		priceErr,
	)
}
