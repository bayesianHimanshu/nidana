package metrics

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/bayesianHimanshu/nidana/shop/internal/timeout"
	"github.com/bayesianHimanshu/nidana/shop/internal/web"
)

func TestCountRequests(t *testing.T) {
	s := New()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /products/{id}", web.Health)
	mux.HandleFunc("POST /orders", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.Handle("GET /metrics", s.Handler())
	h := web.KeepRequestID(s.CountRequests(mux)) // the same order as in the services

	for _, request := range []string{
		"GET /products/mug", "GET /products/lamp?x=1",
		"POST /orders",
		"GET /no/such/path", "GET /neither/is/this",
		"DELETE /orders", // the path exists, but not with this method
		"MADEUP /products/mug",
		"GET /metrics",
	} {
		method, target, _ := strings.Cut(request, " ")
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, target, nil))
	}

	const want = `
# HELP shop_http_requests_total Requests answered.
# TYPE shop_http_requests_total counter
shop_http_requests_total{method="DELETE",route="other",status="405"} 1
shop_http_requests_total{method="GET",route="/products/{id}",status="200"} 2
shop_http_requests_total{method="GET",route="other",status="404"} 2
shop_http_requests_total{method="POST",route="/orders",status="503"} 1
shop_http_requests_total{method="other",route="other",status="405"} 1
`
	if err := testutil.GatherAndCompare(s.Registry, strings.NewReader(want), "shop_http_requests_total"); err != nil {
		t.Error(err)
	}
	if n := testutil.CollectAndCount(s.durations); n != 5 {
		t.Errorf("%d histograms, want 5, one for each counter", n)
	}
}

func TestHandler(t *testing.T) {
	w := httptest.NewRecorder()
	New().Handler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	for _, want := range []string{"go_goroutines ", "process_cpu_seconds_total "} {
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "\n"+want) {
			t.Errorf("got %d without %q", w.Code, want)
		}
	}
}

// A limit that is not an edge would share its bucket with work that succeeded.
func TestEveryTimeoutIsAnEdgeOfABucket(t *testing.T) {
	if !slices.IsSorted(Buckets) {
		t.Error("the buckets are not sorted")
	}
	for name, limit := range map[string]time.Duration{
		"StockDB":                     timeout.StockDB,
		"Reserve":                     timeout.Reserve,
		"Release":                     timeout.Release,
		"Catalog":                     timeout.Catalog,
		"ChargeDB":                    timeout.ChargeDB,
		"Charge":                      timeout.Charge,
		"checkout's longest answer":   timeout.Reserve + timeout.Charge + timeout.Release,
		"Checkout":                    timeout.Checkout,
		"storefront's longest answer": timeout.Catalog + timeout.Checkout,
	} {
		if !slices.Contains(Buckets, limit.Seconds()) {
			t.Errorf("%s is %s, which is not an edge", name, limit)
		}
	}
}
