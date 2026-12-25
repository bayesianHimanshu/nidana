package timeout

import (
	"testing"
	"time"
)

func TestCallersWaitLongerThanTheServicesTheyCall(t *testing.T) {
	if worst := Reserve + Charge + Release; Checkout <= worst {
		t.Errorf("storefront waits %s for checkout, which may take %s", Checkout, worst)
	}
	const writeTimeout = 10 * time.Second // the WriteTimeout in internal/serve
	if worst := Catalog + Checkout; worst >= writeTimeout {
		t.Errorf("storefront may take %s, but must answer within %s", worst, writeTimeout)
	}
}
