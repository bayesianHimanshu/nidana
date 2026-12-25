package main

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

type server struct {
	stock *stock
	log   *slog.Logger
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /reservations", s.handleReserve)
	mux.HandleFunc("DELETE /reservations/{order_id}", s.handleRelease)
	mux.HandleFunc("GET /healthz", web.Health)
	return web.KeepRequestID(mux)
}

func (s *server) handleReserve(w http.ResponseWriter, r *http.Request) {
	var req api.ReserveRequest
	err := web.ReadJSON(w, r, &req)
	if err == nil {
		// errors.Join returns nil if every check does.
		err = errors.Join(
			api.CheckID("order_id", req.OrderID),
			api.CheckID("product_id", req.ProductID),
			api.CheckQuantity(req.Quantity),
		)
	}
	if err != nil {
		web.WriteError(w, s.log, http.StatusBadRequest, api.BadRequest, err.Error())
		return
	}

	log := s.log.With("request_id", web.RequestID(r.Context()), "order_id", req.OrderID,
		"product_id", req.ProductID, "quantity", req.Quantity)
	left, err := s.stock.reserve(req.OrderID, req.ProductID, req.Quantity)
	if err != nil {
		log.Warn("stock not reserved", "left", left, "error", err)
	}
	switch {
	case err == nil:
		log.Info("stock reserved", "left", left)
		web.WriteJSON(w, log, http.StatusCreated, req)
	case errors.Is(err, errUnknownProduct):
		web.WriteError(w, log, http.StatusNotFound, api.UnknownProduct, err.Error())
	case errors.Is(err, errOutOfStock):
		web.WriteError(w, log, http.StatusConflict, api.OutOfStock, err.Error())
	default:
		web.WriteError(w, log, http.StatusConflict, api.Conflict, err.Error())
	}
}

func (s *server) handleRelease(w http.ResponseWriter, r *http.Request) {
	orderID := r.PathValue("order_id")
	if err := api.CheckID("order_id", orderID); err != nil {
		web.WriteError(w, s.log, http.StatusBadRequest, api.BadRequest, err.Error())
		return
	}
	released := s.stock.release(orderID)
	s.log.Info("stock released", "request_id", web.RequestID(r.Context()), "order_id", orderID,
		"product_id", released.product, "quantity", released.quantity)
	w.WriteHeader(http.StatusNoContent)
}
