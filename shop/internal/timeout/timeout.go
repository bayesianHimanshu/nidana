// Package timeout holds how long the shop's services wait for each other.
//
// The numbers belong together, so they are in one place. A caller must wait
// longer than the service it calls may take in total. Otherwise it gives up on
// work that is about to succeed.
package timeout

import "time"

// How long checkout waits. In the worst case it makes all three calls.
const (
	Reserve = 1 * time.Second
	Charge  = 2 * time.Second
	Release = 1 * time.Second
)

// How long storefront waits. In the worst case it makes both calls. Together
// they must stay below the 10 seconds internal/serve allows for an answer.
const (
	Catalog  = 1 * time.Second
	Checkout = 5 * time.Second
)

// Customer is how long our made-up customers wait for storefront. It is longer
// than storefront can take, so they always hear how their order ended.
const Customer = 8 * time.Second

// How long inventory and payments give their database for one request, from
// waiting for a free connection to the end of the commit. They must be shorter
// than checkout's waits above. Otherwise checkout gives up first, and never
// hears whether anything was done.
const (
	StockDB  = 700 * time.Millisecond // for a reserve or a release
	ChargeDB = 1500 * time.Millisecond
)
