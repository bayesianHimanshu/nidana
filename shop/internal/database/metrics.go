package database

import (
	"errors"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/bayesianHimanshu/nidana/shop/internal/metrics"
)

// The outcomes of a transaction that did not fail. The others are the values
// of How.
const (
	success = "success"
	refused = "refused" // the transaction said no, such as "out of stock"
)

// txMetrics counts and times transactions.
type txMetrics struct {
	transactions *prometheus.CounterVec
	durations    *prometheus.HistogramVec
}

// newTxMetrics also shows how many of the connections are in use.
func newTxMetrics(reg prometheus.Registerer, slots chan struct{}) *txMetrics {
	labels := []string{"outcome"}
	m := &txMetrics{
		transactions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "shop_db_transactions_total",
			Help: "Database transactions.",
		}, labels),
		durations: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "shop_db_transaction_duration_seconds",
			Help:    "Time a transaction took, with the wait for a free connection.",
			Buckets: metrics.Buckets,
		}, labels),
	}
	reg.MustRegister(
		m.transactions,
		m.durations,
		// Prometheus calls these functions each time it asks for the metrics.
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "shop_db_connections_in_use",
			Help: "Connections in use by a transaction, or being opened for one.",
		}, func() float64 { return float64(len(slots)) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "shop_db_connections_limit",
			Help: "The most connections this pod uses at once.",
		}, func() float64 { return float64(cap(slots)) }),
	)

	// Begin at 0. Otherwise a counter first appears already at 1, and
	// Prometheus cannot see that it went up.
	for _, outcome := range []string{success, refused} {
		m.transactions.WithLabelValues(outcome)
	}
	for _, how := range hows {
		m.transactions.WithLabelValues(string(how))
	}
	return m
}

func (m *txMetrics) count(err error, took time.Duration) {
	outcome := outcomeOf(err)
	m.transactions.WithLabelValues(outcome).Inc()
	m.durations.WithLabelValues(outcome).Observe(took.Seconds())
}

// outcomeOf returns the outcome of a transaction from what InTx returns.
func outcomeOf(err error) string {
	var failed *Error
	switch {
	case err == nil:
		return success
	case errors.As(err, &failed):
		return string(failed.How)
	default:
		return refused
	}
}
