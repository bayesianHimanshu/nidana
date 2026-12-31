package inject

import (
	_ "embed" // needed for the //go:embed line below

	"github.com/bayesianHimanshu/nidana/internal/truth"
)

//go:embed checkout-discount.patch
var checkoutDiscountPatch []byte

// checkoutDiscount gives 5% off for two or more of the same product. But 95/100
// is 0 in whole numbers, so the total becomes 0. payments refuses to charge that
// with a 400, and checkout answers 502. Orders for one item still work.
var checkoutDiscount = Fault{
	Name:        "checkout-discount",
	Service:     "checkout",
	Description: "a bad release of checkout: every order for two or more items fails",
	Cause:       truth.BadRelease,
	Team:        "Checkout",
	Summary:     "Give 5% off for two or more of the same product",
	patch:       checkoutDiscountPatch,
}
