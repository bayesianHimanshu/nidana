package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
)

func get(t *testing.T, path string, wantStatus int, out any) {
	t.Helper()
	s := &server{products: products, metrics: metrics.New(), log: slog.New(slog.DiscardHandler)}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != wantStatus {
		t.Fatalf("GET %s = %d %s, want %d", path, w.Code, w.Body, wantStatus)
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatalf("GET %s: %v: %s", path, err, w.Body)
	}
}

func TestListProducts(t *testing.T) {
	var got api.ProductList
	get(t, "/products", http.StatusOK, &got)
	if len(got.Products) != len(products) {
		t.Errorf("got %d products, want %d", len(got.Products), len(products))
	}
}

func TestGetProduct(t *testing.T) {
	var got api.Product
	get(t, "/products/mug", http.StatusOK, &got)
	if want := (api.Product{ID: "mug", Name: "Enamel mug", PriceCents: 1450}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestGetUnknownProduct(t *testing.T) {
	var got api.Error
	get(t, "/products/car", http.StatusNotFound, &got)
	if got.Code != api.UnknownProduct {
		t.Errorf("code = %q, want %q", got.Code, api.UnknownProduct)
	}
}

func TestProductsCanBeOrdered(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range products {
		if err := api.CheckID("id", p.ID); err != nil {
			t.Errorf("product %q: %v", p.ID, err)
		}
		if p.PriceCents < 1 || p.PriceCents > api.MaxPriceCents {
			t.Errorf("product %q has price %d", p.ID, p.PriceCents)
		}
		if seen[p.ID] {
			t.Errorf("product %q is listed twice", p.ID)
		}
		seen[p.ID] = true
	}
}
