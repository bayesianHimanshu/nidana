package main

import "github.com/prometheus/client_golang/prometheus"

// outcome is how an order ended. It is a label of shop_orders_total.
type outcome string

const (
	placed        outcome = "placed"
	invalid       outcome = "invalid" // the request was wrong
	outOfStock    outcome = "out of stock"
	declined      outcome = "declined"
	chargeUnknown outcome = "charge unknown" // not placed, but the customer may have paid
	customerLeft  outcome = "customer left"  // before the charge
	failed        outcome = "failed"         // a service did not work; not charged
)

// newOrderCounter returns shop_orders_total, with every outcome at 0. Otherwise
// a counter first appears already at 1, and Prometheus cannot see that it went
// up.
func newOrderCounter(reg prometheus.Registerer) *prometheus.CounterVec {
	orders := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "shop_orders_total",
		Help: "Orders, by how they ended.",
	}, []string{"outcome"})
	reg.MustRegister(orders)
	for _, o := range []outcome{placed, invalid, outOfStock, declined, chargeUnknown, customerLeft, failed} {
		orders.WithLabelValues(string(o))
	}
	return orders
}
