package inject

import (
	_ "embed" // needed for the //go:embed line below
	"time"

	"github.com/bayesianHimanshu/nidana/internal/incident"
	"github.com/bayesianHimanshu/nidana/internal/truth"
)

//go:embed checkout-order-id.patch
var checkoutOrderIDPatch []byte

// checkoutOrderID makes order IDs of 12 characters in base64. Two of its 64
// characters, "+" and "/", are not allowed in an ID. So inventory refuses
// 1 - (62/64)^12 = 31.7% of them with a 400, and checkout answers 502.
//
// The release is not the only recent change. The harmless ones are about inventory
// too, which is where the calls fail.
var checkoutOrderID = Fault{
	Name:        "checkout-order-id",
	Service:     "checkout",
	Description: "a bad release of checkout: about 1 in 3 orders fails; with two harmless changes around it",
	Cause:       truth.BadRelease,
	Team:        "Checkout",
	Summary:     "Make order IDs shorter",
	Harmless: []harmlessChange{
		{After: -25 * time.Minute, Kind: incident.ChangeConfig, Summary: "Raise the wait for inventory answers"},
		{After: 4 * time.Minute, Kind: incident.ChangeConfig, Summary: "Change the stock reservation settings for the sale"},
	},
	patch: checkoutOrderIDPatch,
}
