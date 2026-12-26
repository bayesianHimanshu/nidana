// Package metrics counts the requests one of the shop's services answers, and
// shows all of its metrics to Prometheus.
//
// Every different value of a label makes a new series, which Prometheus keeps
// in memory. So labels only have values from small fixed sets, and never an
// ID, a raw path or the text of an error.
package metrics

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Buckets are the upper edges, in seconds, of the buckets of every histogram.
//
// Normal work takes a few milliseconds, so there are many small ones. From 0.7
// on, they are the limits in package timeout. Work that runs into a limit takes
// slightly longer than that, so it falls in the next bucket and stands out.
var Buckets = []float64{
	0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5,
	0.7, // inventory's database
	1,   // reserving, releasing, and calls to catalog
	1.5, // payments' database
	2,   // charging
	4,   // the longest checkout can take
	5,   // storefront's wait for checkout
	6,   // the longest storefront can take
	10,  // the server cuts off the answer
}

// other is the value of a label for everything we do not name.
const other = "other"

// Service holds the metrics of one service.
type Service struct {
	// Registry has everything that /metrics shows. Each service has its own,
	// not the library's global one, so tests do not share their counts.
	Registry *prometheus.Registry

	requests  *prometheus.CounterVec
	durations *prometheus.HistogramVec
}

// New returns metrics for the requests a service answers, and the usual ones
// about its process and the Go runtime.
func New() *Service {
	labels := []string{"method", "route", "status"}
	s := &Service{
		Registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "shop_http_requests_total",
			Help: "Requests answered.",
		}, labels),
		durations: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "shop_http_request_duration_seconds",
			Help:    "Time to answer a request.",
			Buckets: Buckets,
		}, labels),
	}
	s.Registry.MustRegister(
		s.requests,
		s.durations,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	return s
}

// Handler answers GET /metrics.
func (s *Service) Handler() http.Handler {
	return promhttp.HandlerFor(s.Registry, promhttp.HandlerOpts{})
}

// CountRequests counts and times every request mux answers, except successful
// ones for /metrics.
//
// It must be directly around the mux. The mux writes the pattern it chose into
// the request it is given. The request ID code passes on a copy of the request,
// so from outside that code the pattern cannot be seen.
func (s *Service) CountRequests(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		mux.ServeHTTP(rec, r)

		route := routeOf(r)
		if route == "/metrics" && rec.status < 400 {
			return
		}
		method, status := methodOf(r), strconv.Itoa(rec.status)
		s.requests.WithLabelValues(method, route, status).Inc()
		s.durations.WithLabelValues(method, route, status).Observe(time.Since(start).Seconds())
	})
}

// routeOf returns the path in the pattern that matched, such as
// "/products/{id}". Customers can send any path, so unknown ones are one value.
func routeOf(r *http.Request) string {
	// Our patterns look like "GET /products/{id}". The method has its own label.
	_, route, found := strings.Cut(r.Pattern, " ")
	if !found {
		return other
	}
	return route
}

// methodOf returns the method. Customers can make up their own, so all that we
// do not use are one value.
func methodOf(r *http.Request) string {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodDelete:
		return r.Method
	}
	return other
}

// statusRecorder wraps a ResponseWriter to remember the status code sent.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}
