package call

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
)

// success is the outcome of a call that worked. The others are the kinds of
// failure.
const success = "success"

// Metrics counts and times the calls a service makes to other services.
type Metrics struct {
	calls     *prometheus.CounterVec
	durations *prometheus.HistogramVec
}

// NewMetrics returns the metrics that all clients of one service share.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	labels := []string{"target", "outcome"}
	m := &Metrics{
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "shop_calls_total",
			Help: "Calls to other services.",
		}, labels),
		durations: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "shop_call_duration_seconds",
			Help:    "Time a call to another service took, until the whole answer arrived or we gave up.",
			Buckets: metrics.Buckets,
		}, labels),
	}
	reg.MustRegister(m.calls, m.durations)
	return m
}

// start makes every counter for target begin at 0. Without this, a counter
// first appears after the first call with that outcome, already at 1, and
// Prometheus cannot see that it went up.
func (m *Metrics) start(target string) {
	m.calls.WithLabelValues(target, success)
	for _, kind := range kindNames {
		m.calls.WithLabelValues(target, kind)
	}
}

func (m *Metrics) count(target string, err *Error, took time.Duration) {
	outcome := success
	if err != nil {
		outcome = err.Kind.String()
	}
	m.calls.WithLabelValues(target, outcome).Inc()
	m.durations.WithLabelValues(target, outcome).Observe(took.Seconds())
}
