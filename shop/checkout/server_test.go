package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
	"github.com/bayesianHimanshu/nidana/shop/internal/call"
	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
)

const orderBody = `{"product_id":"mug","quantity":2,"unit_price_cents":1450,"payment_token":"tok_ok"}`

// shop is checkout with stand-ins for inventory and payments. They note every
// call they get. Tests replace onReserve and onCharge to make them misbehave.
type shop struct {
	*server
	onReserve, onCharge http.HandlerFunc
	logs                bytes.Buffer // read it only when no request is running

	mu    sync.Mutex
	calls []string // such as "POST /charges"; order IDs are left out
}

func newShop(t *testing.T) *shop {
	t.Helper()
	sh := &shop{
		onReserve: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
		onCharge:  acceptCharge,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /reservations", func(w http.ResponseWriter, r *http.Request) {
		sh.note("reserve")
		sh.onReserve(w, r)
	})
	mux.HandleFunc("DELETE /reservations/{order_id}", func(w http.ResponseWriter, _ *http.Request) {
		sh.note("release")
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /charges", func(w http.ResponseWriter, r *http.Request) {
		sh.note("charge")
		sh.onCharge(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	m := metrics.New()
	sh.server = &server{
		inventory:      newClient(t, "inventory", srv.URL),
		payments:       newClient(t, "payments", srv.URL),
		reserveTimeout: 5 * time.Second,
		chargeTimeout:  5 * time.Second,
		releaseTimeout: 5 * time.Second,
		metrics:        m,
		orders:         newOrderCounter(m.Registry),
		log:            slog.New(slog.NewJSONHandler(&sh.logs, nil)),
	}
	return sh
}

func newClient(t *testing.T, service, url string) *call.Client {
	t.Helper()
	c, err := call.New(service, url, call.NewMetrics(prometheus.NewRegistry()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (sh *shop) note(what string) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	sh.calls = append(sh.calls, what)
}

func (sh *shop) wantCalls(t *testing.T, want ...string) {
	t.Helper()
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if !slices.Equal(sh.calls, want) {
		t.Errorf("calls = %q, want %q", sh.calls, want)
	}
}

// wantCounted checks that one order was counted, with this outcome, and that
// every other outcome is there with 0.
func (sh *shop) wantCounted(t *testing.T, want outcome) {
	t.Helper()
	for _, o := range []outcome{placed, invalid, outOfStock, declined, chargeUnknown, customerLeft, failed} {
		n := 0.0
		if o == want {
			n = 1
		}
		if got := testutil.ToFloat64(sh.orders.WithLabelValues(string(o))); got != n {
			t.Errorf("%v orders counted as %q, want %v", got, o, n)
		}
	}
	if n := testutil.CollectAndCount(sh.orders); n != 7 {
		t.Errorf("%d outcomes, want 7", n)
	}
}

func acceptCharge(w http.ResponseWriter, r *http.Request) {
	var req api.ChargeRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(api.Charge{ChargeID: "ch_1", OrderID: req.OrderID, AmountCents: req.AmountCents})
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

// place sends an order and returns the status and the code of the error, if any.
func (sh *shop) place(body string) (w *httptest.ResponseRecorder, code string) {
	w = httptest.NewRecorder()
	sh.routes().ServeHTTP(w, httptest.NewRequest("POST", "/orders", strings.NewReader(body)))
	var e api.Error
	_ = json.Unmarshal(w.Body.Bytes(), &e) // code stays empty for a success
	return w, e.Code
}

func TestOrderPlaced(t *testing.T) {
	sh := newShop(t)
	w, _ := sh.place(orderBody)
	if w.Code != http.StatusCreated {
		t.Fatalf("got %d %s, want 201", w.Code, w.Body)
	}
	var order api.Order
	if err := json.Unmarshal(w.Body.Bytes(), &order); err != nil {
		t.Fatal(err)
	}
	if order.OrderID == "" || order.TotalCents != 2900 {
		t.Errorf("order = %+v, want an ID and a total of 2900", order)
	}
	sh.wantCalls(t, "reserve", "charge")
	sh.wantCounted(t, placed)
}

func TestOrderNotPlaced(t *testing.T) {
	const short = 100 * time.Millisecond
	tests := []struct {
		name    string
		prepare func(*shop)
		status  int
		code    string
		calls   []string
		counted outcome
		isError bool // someone has to act on it, so it must be logged as an ERROR
	}{
		{"out of stock", func(sh *shop) {
			sh.onReserve = answer(http.StatusConflict, `{"error":"out_of_stock"}`)
		}, http.StatusConflict, api.OutOfStock, []string{"reserve"}, outOfStock, false},
		{"inventory does not know the product", func(sh *shop) {
			sh.onReserve = answer(http.StatusNotFound, `{"error":"unknown_product"}`)
		}, http.StatusBadGateway, api.ServiceError, []string{"reserve"}, failed, false},
		{"inventory too slow", func(sh *shop) {
			sh.onReserve, sh.reserveTimeout = tooSlow, short
		}, http.StatusGatewayTimeout, api.ServiceSlow, []string{"reserve", "release"}, failed, false},
		{"inventory has no database", func(sh *shop) {
			sh.onReserve = answer(http.StatusServiceUnavailable, `{"error":"service_down"}`)
		}, http.StatusServiceUnavailable, api.ServiceDown, []string{"reserve"}, failed, false},
		{"inventory does not know if it reserved", func(sh *shop) {
			sh.onReserve = answer(http.StatusInternalServerError, `{"error":"service_error"}`)
		}, http.StatusBadGateway, api.ServiceError, []string{"reserve", "release"}, failed, false},
		{"payment declined", func(sh *shop) {
			sh.onCharge = answer(http.StatusPaymentRequired, `{"error":"payment_declined"}`)
		}, http.StatusPaymentRequired, api.PaymentDeclined, []string{"reserve", "charge", "release"}, declined, false},
		{"payments refuses the charge", func(sh *shop) {
			sh.onCharge = answer(http.StatusBadRequest, `{"error":"bad_request"}`)
		}, http.StatusBadGateway, api.ServiceError, []string{"reserve", "charge", "release"}, failed, false},
		{"payments has no database", func(sh *shop) {
			sh.onCharge = answer(http.StatusServiceUnavailable, `{"error":"service_down"}`)
		}, http.StatusServiceUnavailable, api.ServiceDown, []string{"reserve", "charge", "release"}, failed, false},
		{"payments does not know if it charged", func(sh *shop) {
			sh.onCharge = answer(http.StatusInternalServerError, `{"error":"payment_unknown"}`)
		}, http.StatusBadGateway, api.PaymentUnknown, []string{"reserve", "charge", "release"}, chargeUnknown, true},
		{"payments answers 503 without saying why", func(sh *shop) {
			sh.onCharge = answer(http.StatusServiceUnavailable, "")
		}, http.StatusBadGateway, api.PaymentUnknown, []string{"reserve", "charge", "release"}, chargeUnknown, true},
		{"payments too slow", func(sh *shop) {
			sh.onCharge, sh.chargeTimeout = tooSlow, short
		}, http.StatusGatewayTimeout, api.PaymentUnknown, []string{"reserve", "charge", "release"}, chargeUnknown, true},
		{"payments cut off", func(sh *shop) {
			sh.onCharge = func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
		}, http.StatusBadGateway, api.PaymentUnknown, []string{"reserve", "charge", "release"}, chargeUnknown, true},
		{"payments breaks", func(sh *shop) {
			sh.onCharge = answer(http.StatusInternalServerError, "")
		}, http.StatusBadGateway, api.PaymentUnknown, []string{"reserve", "charge", "release"}, chargeUnknown, true},
		{"payments confirms another charge", func(sh *shop) {
			sh.onCharge = answer(http.StatusCreated, `{"charge_id":"ch_1","order_id":"other","amount_cents":1}`)
		}, http.StatusBadGateway, api.PaymentUnknown, []string{"reserve", "charge", "release"}, chargeUnknown, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh := newShop(t)
			tt.prepare(sh)
			w, code := sh.place(orderBody)
			if w.Code != tt.status || code != tt.code {
				t.Errorf("got %d %s, want %d %s", w.Code, code, tt.status, tt.code)
			}
			sh.wantCalls(t, tt.calls...)
			sh.wantCounted(t, tt.counted)
			if isError := strings.Contains(sh.logs.String(), `"level":"ERROR"`); isError != tt.isError {
				t.Errorf("logged an ERROR = %v, want %v:\n%s", isError, tt.isError, &sh.logs)
			}
		})
	}
}

func TestPaymentsDown(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close() // nothing listens there now
	sh := newShop(t)
	sh.payments = newClient(t, "payments", down.URL)

	w, code := sh.place(orderBody)
	if w.Code != http.StatusServiceUnavailable || code != api.ServiceDown {
		t.Errorf("got %d %s, want 503 %s", w.Code, code, api.ServiceDown)
	}
	sh.wantCalls(t, "reserve", "release")
}

func TestStockThatCannotBeReleasedIsAnError(t *testing.T) {
	sh := newShop(t)
	gone := httptest.NewServer(answer(http.StatusCreated, ""))
	sh.inventory = newClient(t, "inventory", gone.URL)
	sh.onCharge = func(w http.ResponseWriter, _ *http.Request) {
		gone.Close() // inventory goes down between the reserve and the release
		answer(http.StatusPaymentRequired, `{"error":"payment_declined"}`)(w, nil)
	}

	if w, code := sh.place(orderBody); w.Code != http.StatusPaymentRequired || code != api.PaymentDeclined {
		t.Errorf("got %d %s, want 402 %s", w.Code, code, api.PaymentDeclined)
	}
	if !strings.Contains(sh.logs.String(), "stock not released") {
		t.Errorf("want an ERROR about the stock, got:\n%s", &sh.logs)
	}
}

// customer is a real connection to checkout that a test can cut.
type customer struct {
	leave  func()                 // cuts the connection and waits until checkout notices
	finish func() (status string) // waits for checkout to finish, and returns what it logged
}

// connect sends an order over a real connection, in the background.
func connect(t *testing.T, sh *shop) customer {
	t.Helper()
	noticed := make(chan struct{}) // closed when checkout sees the customer leave
	done := make(chan struct{})    // closed when checkout is finished with the order
	h := sh.routes()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		context.AfterFunc(r.Context(), func() { close(noticed) })
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		req, err := http.NewRequestWithContext(ctx, "POST", srv.URL+"/orders", strings.NewReader(orderBody))
		if err != nil {
			t.Error(err)
			return
		}
		if resp, err := http.DefaultClient.Do(req); err == nil { // the error is expected
			_ = resp.Body.Close()
		}
	}()
	return customer{
		leave:  func() { cancel(); <-noticed },
		finish: func() string { <-done; return sh.logs.String() },
	}
}

func TestCustomerLeavesDuringTheCharge(t *testing.T) {
	tests := []struct {
		name   string
		charge http.HandlerFunc // how payments answers, after the customer left
		calls  []string
		logged string
	}{
		{"charge works", acceptCharge, []string{"reserve", "charge"}, "order placed"},
		{"charge is declined", answer(http.StatusPaymentRequired, `{"error":"payment_declined"}`),
			[]string{"reserve", "charge", "release"}, "payment declined"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sh := newShop(t)
			charging, answerNow := make(chan struct{}), make(chan struct{})
			sh.onCharge = func(w http.ResponseWriter, r *http.Request) {
				close(charging)
				<-answerNow
				tt.charge(w, r)
			}

			c := connect(t, sh)
			<-charging
			c.leave()
			close(answerNow)

			logs := c.finish()
			if !strings.Contains(logs, tt.logged) || strings.Contains(logs, `"level":"ERROR"`) {
				t.Errorf("want %q and no ERROR, got:\n%s", tt.logged, logs)
			}
			sh.wantCalls(t, tt.calls...)
		})
	}
}

func TestCustomerLeavesDuringTheReserve(t *testing.T) {
	sh := newShop(t)
	reserving := make(chan struct{})
	sh.onReserve = func(w http.ResponseWriter, r *http.Request) {
		close(reserving)
		tooSlow(w, r)
	}

	c := connect(t, sh)
	<-reserving
	c.leave()
	c.finish()
	sh.wantCalls(t, "reserve", "release") // and no charge
	sh.wantCounted(t, customerLeft)
}

// leaveAfter cancels a request's context as soon as an answer has arrived
// in full. It stands in for a customer who leaves between two calls.
type leaveAfter struct{ leave func() }

func (l leaveAfter) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	l.leave()
	return resp, nil
}

func TestCustomerLeavesBetweenReserveAndCharge(t *testing.T) {
	sh := newShop(t)
	ctx, cancel := context.WithCancel(t.Context())
	sh.inventory.HTTP = &http.Client{Transport: leaveAfter{cancel}}

	w := httptest.NewRecorder()
	sh.routes().ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", "/orders", strings.NewReader(orderBody)))
	if w.Code != call.StatusClientGone {
		t.Errorf("got %d, want %d", w.Code, call.StatusClientGone)
	}
	sh.wantCalls(t, "reserve", "release") // and no charge
	sh.wantCounted(t, customerLeft)
}

func TestBadOrders(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":                             `mug`,
		"no product":                           `{"quantity":1,"unit_price_cents":1450,"payment_token":"tok_ok"}`,
		"no quantity":                          `{"product_id":"mug","unit_price_cents":1450,"payment_token":"tok_ok"}`,
		"no price":                             `{"product_id":"mug","quantity":1,"payment_token":"tok_ok"}`,
		"no token":                             `{"product_id":"mug","quantity":1,"unit_price_cents":1450}`,
		"price is not a whole number of cents": `{"product_id":"mug","quantity":1,"unit_price_cents":14.5,"payment_token":"tok_ok"}`,
	} {
		t.Run(name, func(t *testing.T) {
			sh := newShop(t)
			if w, code := sh.place(body); w.Code != http.StatusBadRequest || code != api.BadRequest {
				t.Errorf("got %d %s, want 400 %s", w.Code, code, api.BadRequest)
			}
			sh.wantCalls(t) // none
			sh.wantCounted(t, invalid)
		})
	}
}
