package main

import (
	"log/slog"
	"net/http"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

// products is everything the shop sells. inventory has the stock of each.
var products = []api.Product{
	{ID: "mug", Name: "Enamel mug", PriceCents: 1450},
	{ID: "tshirt", Name: "Plain T-shirt", PriceCents: 1999},
	{ID: "notebook", Name: "Dotted notebook", PriceCents: 875},
	{ID: "poster", Name: "Mountain poster", PriceCents: 2400},
	{ID: "lamp", Name: "Desk lamp", PriceCents: 5995},
}

// server answers questions about products. Nothing changes them, so requests
// can read them at the same time without a lock.
type server struct {
	products []api.Product
	metrics  *metrics.Service
	log      *slog.Logger
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products", s.handleList)
	mux.HandleFunc("GET /products/{id}", s.handleGet)
	mux.HandleFunc("GET /healthz", web.Health)
	mux.Handle("GET /metrics", s.metrics.Handler())
	return web.KeepRequestID(s.metrics.CountRequests(mux))
}

func (s *server) handleList(w http.ResponseWriter, _ *http.Request) {
	web.WriteJSON(w, s.log, http.StatusOK, api.ProductList{Products: s.products})
}

func (s *server) handleGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	for _, p := range s.products {
		if p.ID == id {
			web.WriteJSON(w, s.log, http.StatusOK, p)
			return
		}
	}
	web.WriteError(w, s.log, http.StatusNotFound, api.UnknownProduct, "there is no such product")
}
