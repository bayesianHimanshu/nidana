package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/database"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

// maxAmountCents is the largest possible order.
const maxAmountCents = api.MaxQuantity * api.MaxPriceCents

// server charges orders. It never logs a payment token.
type server struct {
	db      *database.DB
	ledger  *ledger
	metrics *metrics.Service
	log     *slog.Logger
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /charges", s.handleCharge)
	mux.HandleFunc("GET /healthz", web.Health)
	mux.HandleFunc("GET /readyz", s.db.Ready)
	mux.Handle("GET /metrics", s.metrics.Handler())
	return web.KeepRequestID(s.metrics.CountRequests(mux))
}

func (s *server) handleCharge(w http.ResponseWriter, r *http.Request) {
	var req api.ChargeRequest
	err := web.ReadJSON(w, r, &req)
	if err == nil {
		// errors.Join returns nil if every check does.
		err = errors.Join(
			api.CheckID("order_id", req.OrderID),
			api.CheckToken(req.PaymentToken),
			checkAmount(req.AmountCents),
		)
	}
	if err != nil {
		web.WriteError(w, s.log, http.StatusBadRequest, api.BadRequest, err.Error())
		return
	}

	log := s.log.With("request_id", web.RequestID(r.Context()), "order_id", req.OrderID, "amount_cents", req.AmountCents)
	charge, isNew, err := s.ledger.charge(r.Context(), req.OrderID, req.AmountCents, req.PaymentToken)
	var failed *database.Error
	switch {
	case errors.As(err, &failed):
		failed.Log(log)
		// If nothing was changed, this is 503 service_down: checkout relies on
		// it to know that the customer was not charged.
		status, code, message := failed.Reply()
		if failed.How == database.CommitUnclear {
			code, message = api.PaymentUnknown, "the database failed; we do not know if the payment was taken"
		}
		web.WriteError(w, log, status, code, message)
	case errors.Is(err, errDeclined):
		log.Warn("payment declined")
		web.WriteError(w, log, http.StatusPaymentRequired, api.PaymentDeclined, err.Error())
	case err != nil:
		log.Warn("not charged", "error", err)
		web.WriteError(w, log, http.StatusConflict, api.Conflict, err.Error())
	case !isNew:
		log.Info("already charged", "charge_id", charge.ChargeID)
		web.WriteJSON(w, log, http.StatusOK, charge)
	default:
		log.Info("charged", "charge_id", charge.ChargeID)
		web.WriteJSON(w, log, http.StatusCreated, charge)
	}
}

func checkAmount(cents int64) error {
	if cents < 1 || cents > maxAmountCents {
		return fmt.Errorf("amount_cents must be from 1 to %d", int64(maxAmountCents))
	}
	return nil
}
