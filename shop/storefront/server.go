package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/call"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

type server struct {
	catalog  *call.Client
	checkout *call.Client

	// How long to wait for each call. Tests use shorter ones.
	catalogTimeout, checkoutTimeout time.Duration

	metrics *metrics.Service
	log     *slog.Logger
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products", s.handleProducts)
	mux.HandleFunc("POST /orders", s.handleOrder)
	mux.HandleFunc("GET /healthz", web.Health)
	mux.Handle("GET /metrics", s.metrics.Handler())
	return web.NewRequestID(s.metrics.CountRequests(mux))
}

func (s *server) handleProducts(w http.ResponseWriter, r *http.Request) {
	log := s.log.With("request_id", web.RequestID(r.Context()))

	var list api.ProductList
	err := s.catalog.Do(r.Context(), s.catalogTimeout, http.MethodGet, "/products", nil, &list, func() error {
		// Without this, an answer with no list in it would look like an empty shop.
		if list.Products == nil {
			return errors.New("it has no list of products")
		}
		return nil
	})
	if err != nil {
		log.Warn("cannot list products", "error", err)
		status, code, message := err.Reply()
		web.WriteError(w, log, status, code, message)
		return
	}
	web.WriteJSON(w, log, http.StatusOK, list)
}

// customerOrder is what a customer sends. It has no price, and ReadJSON
// refuses an order that has one: the price always comes from catalog.
type customerOrder struct {
	ProductID    string `json:"product_id"`
	Quantity     int    `json:"quantity"`
	PaymentToken string `json:"payment_token"`
}

func (s *server) handleOrder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := s.log.With("request_id", web.RequestID(ctx))

	var req customerOrder
	err := web.ReadJSON(w, r, &req)
	if err == nil {
		// errors.Join returns nil if every check does.
		err = errors.Join(
			api.CheckID("product_id", req.ProductID),
			api.CheckQuantity(req.Quantity),
			api.CheckToken(req.PaymentToken),
		)
	}
	if err != nil {
		web.WriteError(w, log, http.StatusBadRequest, api.BadRequest, err.Error())
		return
	}

	price, callErr := s.price(ctx, req.ProductID)
	if callErr != nil {
		log.Warn("order not placed: no price", "product_id", req.ProductID, "error", callErr)
		if callErr.Answered(http.StatusNotFound, api.UnknownProduct) {
			web.WriteError(w, log, http.StatusNotFound, api.UnknownProduct, "there is no such product")
			return
		}
		status, code, message := callErr.Reply()
		web.WriteError(w, log, status, code, message)
		return
	}
	if ctx.Err() != nil {
		log.Warn("order not placed: the customer left before checkout")
		web.WriteError(w, log, call.StatusClientGone, api.ClientGone, "the request was cancelled")
		return
	}

	var order api.Order
	callErr = s.checkout.Do(ctx, s.checkoutTimeout, http.MethodPost, "/orders", api.OrderRequest{
		ProductID:      req.ProductID,
		Quantity:       req.Quantity,
		UnitPriceCents: price,
		PaymentToken:   req.PaymentToken,
	}, &order, func() error {
		if order.OrderID == "" {
			return errors.New("it has no order ID")
		}
		return nil
	})
	if callErr != nil {
		s.orderFailed(w, log, callErr)
		return
	}
	web.WriteJSON(w, log, http.StatusCreated, order)
}

// price looks up what one of a product costs, in cents.
func (s *server) price(ctx context.Context, productID string) (int64, *call.Error) {
	var p api.Product
	err := s.catalog.Do(ctx, s.catalogTimeout, http.MethodGet, "/products/"+productID, nil, &p, func() error {
		if p.ID != productID || p.PriceCents < 1 {
			return errors.New("it is another product, or has no price")
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return p.PriceCents, nil
}

// orderFailed answers a customer whose order checkout did not confirm.
func (s *server) orderFailed(w http.ResponseWriter, log *slog.Logger, err *call.Error) {
	status, code, message := err.Reply()
	switch {
	case toldUsWhy(err):
		// Checkout knows best what happened, so pass on its answer.
		log.Warn("order not placed", "error", err)
		status, code, message = err.Status, err.Answer.Code, err.Answer.Message
	case err.MayHaveWorked():
		// Saying the order failed could be false, and would invite the
		// customer to order again and pay twice.
		log.Error("order outcome unknown", "error", err)
		code = api.OrderUnknown
		message = "we do not know if your order was placed; before ordering again, contact us with the X-Request-ID of this answer"
	default:
		log.Warn("order not placed", "error", err)
	}
	web.WriteError(w, log, status, code, message)
}

// toldUsWhy reports whether checkout itself said why it did not place the order.
func toldUsWhy(err *call.Error) bool {
	if err.Kind != call.Refused || err.Answer.Code == "" {
		return false
	}
	switch err.Status {
	case http.StatusConflict, http.StatusPaymentRequired,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}
