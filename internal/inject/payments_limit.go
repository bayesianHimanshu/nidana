package inject

import (
	_ "embed" // needed for the //go:embed line below
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

//go:embed payments-limit.patch
var paymentsLimitPatch []byte

// paymentsLimit adds a limit of $5,000 for one charge. But amounts are in cents, and
// the code compares them with 5000, so payments refuses everything over $50 with a
// 400, and checkout answers 502. Only the lamp costs that much, for one piece or two,
// so 1 in 5 orders fails.
//
// The harmless change is in checkout, and is the only recent one there. But a short
// wait would give timeouts and not a 400, and orders still worked after it.
var paymentsLimit = Fault{
	Name:        "payments-limit",
	Service:     "payments",
	AlsoBreaks:  []string{"checkout", "storefront"},
	Description: "a bad release of payments: 1 in 5 orders fails in checkout; with a harmless change in checkout before it",
	Cause:       truth.BadRelease,
	Team:        "Payments",
	Summary:     "Refuse charges over $5,000",
	Harmless: []harmlessChange{
		{Service: "checkout", After: -6 * time.Minute, Kind: incident.ChangeConfig, Summary: "Shorten the wait for payment answers"},
	},
	patch: paymentsLimitPatch,
}
