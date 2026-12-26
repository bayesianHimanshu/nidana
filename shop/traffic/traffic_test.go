package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bayesianHimanshu/nidana/shop/internal/api"
)

// recorder notes when each visit starts and what it plans.
type recorder struct {
	mu     sync.Mutex
	starts []time.Duration // since the test began
	plans  []plan
}

// newTraffic returns traffic with visits that take this long, and a recorder.
// Call it inside synctest.Test, so that time is the made-up time of the test.
func newTraffic(seed uint64, maxWaiting int, takes time.Duration, logs io.Writer) (*traffic, *recorder) {
	began := time.Now()
	rec := &recorder{}
	return &traffic{
		interval:   500 * time.Millisecond,
		maxWaiting: maxWaiting,
		random:     rand.New(rand.NewPCG(seed, 0)),
		log:        slog.New(slog.NewJSONHandler(logs, nil)),
		visit: func(p plan) result {
			rec.mu.Lock()
			rec.starts = append(rec.starts, time.Since(began))
			rec.plans = append(rec.plans, p)
			rec.mu.Unlock()
			time.Sleep(takes)
			return result{ended: onlyListed, took: takes}
		},
	}, rec
}

// runFor runs t for this long and then stops it. It returns how long t still
// needed to stop.
func runFor(t *traffic, d time.Duration) time.Duration {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	start := time.Now()
	t.run(ctx)
	return time.Since(start) - d
}

// Each visit takes 7s, and a new one must still start every 0.5s.
func TestVisitsStartOnTimeWhenTheShopIsSlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr, rec := newTraffic(1, 50, 7*time.Second, io.Discard)
		stopping := runFor(tr, 10*time.Second-time.Millisecond)

		if len(rec.starts) != 20 {
			t.Fatalf("%d visits in 10s, want 20", len(rec.starts))
		}
		for i, start := range rec.starts {
			if want := time.Duration(i) * 500 * time.Millisecond; start != want {
				t.Errorf("visit %d started at %s, want %s", i, start, want)
			}
		}
		// The last one started at 9.5s, and must be allowed to finish.
		if want := 6500*time.Millisecond + time.Millisecond; stopping != want {
			t.Errorf("stopping took %s, want %s", stopping, want)
		}
	})
}

func TestVisitsAreSkippedWhenTooManyWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		tr, rec := newTraffic(1, 3, time.Hour, &logs)
		runFor(tr, 10*time.Second-time.Millisecond)
		if len(rec.starts) != 3 {
			t.Errorf("%d visits started, want 3", len(rec.starts))
		}
		if !strings.Contains(logs.String(), `"visits":3,"skipped":17`) {
			t.Errorf("want 3 visits and 17 skipped, got:\n%s", &logs)
		}
	})
}

func TestSummaryEveryMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		tr, _ := newTraffic(1, 50, 10*time.Millisecond, &logs)
		runFor(tr, 150*time.Second)

		var visits []int
		for line := range strings.Lines(logs.String()) {
			var s struct {
				Msg    string `json:"msg"`
				Visits int    `json:"visits"`
			}
			if err := json.Unmarshal([]byte(line), &s); err != nil || s.Msg != "summary" {
				t.Fatalf("want only summaries, got %s", line)
			}
			visits = append(visits, s.Visits)
		}
		// At 60s, a visit starts at the same moment as the summary is logged.
		// Either may be first.
		total := 0
		for _, n := range visits {
			total += n
		}
		if len(visits) != 3 || visits[0] != 120 || total < 300 || total > 301 {
			t.Errorf("visits = %v, want 3 summaries, with 120 in the first and 300 or 301 together", visits)
		}
	})
}

func TestTheSameSeedMakesTheSameChoices(t *testing.T) {
	plans := func(seed uint64, maxWaiting int, takes time.Duration) (plans []plan) {
		synctest.Test(t, func(_ *testing.T) {
			tr, rec := newTraffic(seed, maxWaiting, takes, io.Discard)
			runFor(tr, 20*time.Second)
			plans = rec.plans
		})
		return plans
	}
	fast, slow := plans(7, 50, 0), plans(7, 50, 15*time.Second)
	if !slices.Equal(fast, slow) {
		t.Error("the choices depend on how fast the shop is")
	}
	if slices.Equal(fast, plans(8, 50, 0)) {
		t.Error("another seed made the same choices")
	}
}

func TestChoices(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 0))
	const visits = 100_000
	var orders, declined, two float64
	for range visits {
		p := newPlan(random)
		if p.product < 0 || p.product >= 1 || p.quantity < 1 || p.quantity > 2 {
			t.Fatalf("impossible plan %+v", p)
		}
		if p.order {
			orders++
			if p.declined {
				declined++
			}
			if p.quantity == 2 {
				two++
			}
		}
	}
	for name, share := range map[string]struct{ got, low, high float64 }{
		"visits that order":   {orders / visits, 0.19, 0.21},
		"orders declined":     {declined / orders, 0.016, 0.024},
		"orders of two items": {two / orders, 0.48, 0.52},
	} {
		if share.got < share.low || share.got > share.high {
			t.Errorf("%s: %.3f, want from %.3f to %.3f", name, share.got, share.low, share.high)
		}
	}
}

func TestVisit(t *testing.T) {
	const list = `{"products":[{"id":"mug"},{"id":"lamp"}]}`
	look, buy := plan{}, plan{order: true, product: 0.99, quantity: 2}
	tests := []struct {
		name        string
		plan        plan
		listStatus  int
		list        string
		orderStatus int
		orderAnswer string
		want        ending
		wantOrder   string // what storefront must get, or "" for no order
	}{
		{"only looks", look, 200, list, 0, "", onlyListed, ""},
		{"orders the last product", buy, 200, list, 201, `{"order_id":"ord_1"}`, orderPlaced, `{"product_id":"lamp","quantity":2,"payment_token":"tok_ok"}`},
		{"declined", plan{order: true, quantity: 1, declined: true}, 200, list, 402, `{"error":"payment_declined"}`, orderDeclined, `{"product_id":"mug","quantity":1,"payment_token":"tok_declined"}`},
		{"out of stock", buy, 200, list, 409, `{"error":"out_of_stock"}`, orderOutOfStock, `{"product_id":"lamp","quantity":2,"payment_token":"tok_ok"}`},
		{"shop down for orders", buy, 200, list, 503, `{"error":"service_down"}`, orderFailed, `{"product_id":"lamp","quantity":2,"payment_token":"tok_ok"}`},
		{"shop down", buy, 503, `{"error":"service_down"}`, 0, "", listFailed, ""},
		{"no products", buy, 200, `{"products":[]}`, 0, "", listFailed, ""},
		{"not JSON", buy, 200, `hello`, 0, "", listFailed, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var orders []string
			mux := http.NewServeMux()
			mux.HandleFunc("GET /products", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.listStatus)
				_, _ = io.WriteString(w, tt.list)
			})
			mux.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				orders = append(orders, string(raw))
				w.WriteHeader(tt.orderStatus)
				_, _ = io.WriteString(w, tt.orderAnswer)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()

			c := &customer{baseURL: srv.URL, http: newHTTPClient()}
			r := c.visit(tt.plan)
			failed := tt.want == listFailed || tt.want == orderFailed
			if r.ended != tt.want || (r.failure != "") != failed {
				t.Errorf("got %+v, want ending %d", r, tt.want)
			}
			if got := strings.Join(orders, "\n"); got != tt.wantOrder {
				t.Errorf("storefront got the orders %q, want %q", got, tt.wantOrder)
			}
		})
	}
}

// Whatever goes wrong, a customer orders only once.
func TestAnOrderIsNeverSentAgain(t *testing.T) {
	orders := 0
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.ProductList{Products: []api.Product{{ID: "mug"}}})
	})
	mux.HandleFunc("POST /orders", func(http.ResponseWriter, *http.Request) {
		orders++
		panic(http.ErrAbortHandler) // makes the server drop the connection
	})
	srv := httptest.NewServer(mux)
	c := &customer{baseURL: srv.URL, http: newHTTPClient()}
	r := c.visit(plan{order: true, quantity: 1})
	srv.Close() // waits for the handlers, so that reading orders is safe
	if r.ended != orderFailed || orders != 1 {
		t.Errorf("got %+v and %d orders, want a failure and 1 order", r, orders)
	}
}

func TestCheckFlags(t *testing.T) {
	const good = "http://127.0.0.1:8090"
	if err := check(good, 2, 50); err != nil {
		t.Errorf("good flags: %v", err)
	}
	for _, url := range []string{"", "storefront:8090", "http://", "ftp://storefront"} {
		if check(url, 2, 50) == nil {
			t.Errorf("URL %q was accepted", url)
		}
	}
	for _, rate := range []float64{0, -1, maxRate + 1} {
		if check(good, rate, 50) == nil {
			t.Errorf("rate %v was accepted", rate)
		}
	}
	if check(good, 2, 0) == nil {
		t.Error("0 visits at once was accepted")
	}
}
