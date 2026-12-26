package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/call"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

const (
	orderBody = `{"product_id":"mug","quantity":2,"payment_token":"tok_ok"}`
	mug       = `{"id":"mug","name":"Enamel mug","price_cents":1450}`
	placed    = `{"order_id":"ord_1","product_id":"mug","quantity":2,"total_cents":2900}`
)

// shop is storefront with stand-ins for catalog and checkout.
type shop struct {
	*server
	logs bytes.Buffer
}

func newShop(t *testing.T, catalog, checkout http.HandlerFunc) *shop {
	t.Helper()
	sh := &shop{}
	sh.server = &server{
		catalog:         newClient(t, "catalog", catalog),
		checkout:        newClient(t, "checkout", checkout),
		catalogTimeout:  5 * time.Second,
		checkoutTimeout: 5 * time.Second,
		metrics:         metrics.New(),
		log:             slog.New(slog.NewJSONHandler(&sh.logs, nil)),
	}
	return sh
}

// newClient starts a stand-in service. A nil handler means it is down.
func newClient(t *testing.T, service string, h http.HandlerFunc) *call.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	if h == nil {
		srv.Close() // nothing listens there now
	} else {
		t.Cleanup(srv.Close)
	}
	c, err := call.New(service, srv.URL, call.NewMetrics(prometheus.NewRegistry()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// answer returns a handler that always gives the same answer.
func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// tooSlow reads the request, then waits until the caller gives up.
func tooSlow(_ http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body) // or the server does not notice that the caller left
	<-r.Context().Done()
}

func cutOff(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }

// send makes a request and returns the answer and the code of the error, if any.
func (sh *shop) send(method, path, body string) (w *httptest.ResponseRecorder, code string) {
	w = httptest.NewRecorder()
	sh.routes().ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	var e api.Error
	_ = json.Unmarshal(w.Body.Bytes(), &e) // code stays empty for a success
	return w, e.Code
}

func TestListProducts(t *testing.T) {
	tests := []struct {
		name    string
		catalog http.HandlerFunc
		status  int
	}{
		{"good", answer(http.StatusOK, `{"products":[`+mug+`]}`), http.StatusOK},
		{"nothing for sale", answer(http.StatusOK, `{"products":[]}`), http.StatusOK},
		{"no list in the answer", answer(http.StatusOK, `{}`), http.StatusBadGateway},
		{"catalog breaks", answer(http.StatusInternalServerError, ""), http.StatusBadGateway},
		{"catalog down", nil, http.StatusServiceUnavailable},
		{"catalog too slow", tooSlow, http.StatusGatewayTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh := newShop(t, tt.catalog, nil)
			if tt.status == http.StatusGatewayTimeout {
				sh.catalogTimeout = 100 * time.Millisecond
			}
			w, _ := sh.send("GET", "/products", "")
			if w.Code != tt.status {
				t.Errorf("got %d %s, want %d", w.Code, w.Body, tt.status)
			}
			if hasList := strings.Contains(w.Body.String(), `"products"`); hasList != (tt.status == http.StatusOK) {
				t.Errorf("only a success may have a list of products, got %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestOrderUsesThePriceInCatalog(t *testing.T) {
	var got api.OrderRequest
	var gotID string
	sh := newShop(t, answer(http.StatusOK, mug), func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		gotID = r.Header.Get(web.RequestIDHeader)
		answer(http.StatusCreated, placed)(w, r)
	})
	w, _ := sh.send("POST", "/orders", orderBody)

	if w.Code != http.StatusCreated || strings.TrimSpace(w.Body.String()) != placed {
		t.Errorf("got %d %s, want 201 %s", w.Code, w.Body, placed)
	}
	if want := (api.OrderRequest{ProductID: "mug", Quantity: 2, UnitPriceCents: 1450, PaymentToken: "tok_ok"}); got != want {
		t.Errorf("checkout got %+v, want %+v", got, want)
	}
	if id := w.Header().Get(web.RequestIDHeader); id == "" || id != gotID {
		t.Errorf("the customer got request ID %q, checkout got %q; want the same", id, gotID)
	}
}

func TestOrderNotPlaced(t *testing.T) {
	catalogWorks := answer(http.StatusOK, mug)
	tests := []struct {
		name              string
		catalog, checkout http.HandlerFunc
		status            int
		code              string
	}{
		{"unknown product", answer(http.StatusNotFound, `{"error":"unknown_product"}`), nil, http.StatusNotFound, api.UnknownProduct},
		{"404 that is not about the product", answer(http.StatusNotFound, "404 page not found"), nil, http.StatusBadGateway, api.ServiceError},
		{"product without a price", answer(http.StatusOK, `{"id":"mug"}`), nil, http.StatusBadGateway, api.ServiceError},
		{"catalog down", nil, nil, http.StatusServiceUnavailable, api.ServiceDown},
		{"checkout down", catalogWorks, nil, http.StatusServiceUnavailable, api.ServiceDown},
		{"checkout refuses the request", catalogWorks, answer(http.StatusBadRequest, `{"error":"bad_request"}`), http.StatusBadGateway, api.ServiceError},
		{"out of stock", catalogWorks, answer(http.StatusConflict, `{"error":"out_of_stock"}`), http.StatusConflict, api.OutOfStock},
		{"declined", catalogWorks, answer(http.StatusPaymentRequired, `{"error":"payment_declined"}`), http.StatusPaymentRequired, api.PaymentDeclined},
		{"payments down", catalogWorks, answer(http.StatusServiceUnavailable, `{"error":"service_down"}`), http.StatusServiceUnavailable, api.ServiceDown},
		{"payments too slow", catalogWorks, answer(http.StatusGatewayTimeout, `{"error":"payment_unknown"}`), http.StatusGatewayTimeout, api.PaymentUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh := newShop(t, tt.catalog, tt.checkout)
			w, code := sh.send("POST", "/orders", orderBody)
			if w.Code != tt.status || code != tt.code {
				t.Errorf("got %d %s, want %d %s", w.Code, code, tt.status, tt.code)
			}
			if strings.Contains(sh.logs.String(), "outcome unknown") {
				t.Errorf("the order was certainly not placed, but the log says:\n%s", &sh.logs)
			}
		})
	}
}

// When checkout got the order but gave no usable answer, the order may exist.
func TestOrderOutcomeUnknown(t *testing.T) {
	tests := []struct {
		name     string
		checkout http.HandlerFunc
		status   int
	}{
		{"checkout too slow", tooSlow, http.StatusGatewayTimeout},
		{"connection cut after sending", cutOff, http.StatusBadGateway},
		{"checkout breaks", answer(http.StatusInternalServerError, ""), http.StatusBadGateway},
		{"success without an order ID", answer(http.StatusCreated, `{}`), http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh := newShop(t, answer(http.StatusOK, mug), tt.checkout)
			if tt.status == http.StatusGatewayTimeout {
				sh.checkoutTimeout = 100 * time.Millisecond
			}
			w, code := sh.send("POST", "/orders", orderBody)
			if w.Code != tt.status || code != api.OrderUnknown {
				t.Errorf("got %d %s, want %d %s", w.Code, code, tt.status, api.OrderUnknown)
			}
			if !strings.Contains(w.Body.String(), "do not know if your order was placed") {
				t.Errorf("the customer is not told that the outcome is unknown: %s", w.Body)
			}

			var line struct {
				Level     string `json:"level"`
				Msg       string `json:"msg"`
				RequestID string `json:"request_id"`
			}
			if err := json.Unmarshal(sh.logs.Bytes(), &line); err != nil {
				t.Fatalf("want one log line: %v:\n%s", err, &sh.logs)
			}
			if line.Level != "ERROR" || line.Msg != "order outcome unknown" ||
				line.RequestID == "" || line.RequestID != w.Header().Get(web.RequestIDHeader) {
				t.Errorf("log line = %+v, want an ERROR with request ID %q", line, w.Header().Get(web.RequestIDHeader))
			}
		})
	}
}

func TestBadOrders(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":            `mug`,
		"sends its own price": `{"product_id":"mug","quantity":1,"payment_token":"tok_ok","unit_price_cents":1}`,
		"path in the ID":      `{"product_id":"../orders","quantity":1,"payment_token":"tok_ok"}`,
		"no quantity":         `{"product_id":"mug","payment_token":"tok_ok"}`,
		"too many":            `{"product_id":"mug","quantity":101,"payment_token":"tok_ok"}`,
		"not a token":         `{"product_id":"mug","quantity":1,"payment_token":"0000111122223333"}`,
	} {
		t.Run(name, func(t *testing.T) {
			// Both services are down, so any call would give a 503 instead.
			sh := newShop(t, nil, nil)
			if w, code := sh.send("POST", "/orders", body); w.Code != http.StatusBadRequest || code != api.BadRequest {
				t.Errorf("got %d %s, want 400 %s", w.Code, code, api.BadRequest)
			}
		})
	}
}

func TestHealthIgnoresOtherServices(t *testing.T) {
	sh := newShop(t, nil, nil) // both down
	if w, _ := sh.send("GET", "/healthz", ""); w.Code != http.StatusOK {
		t.Errorf("got %d, want 200", w.Code)
	}
}
