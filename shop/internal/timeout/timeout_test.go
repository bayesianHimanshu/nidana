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
	if worst := Catalog + Checkout; Customer <= worst {
		t.Errorf("customers wait %s for storefront, which may take %s", Customer, worst)
	}
}

func TestServicesGiveUpOnTheirDatabaseBeforeTheirCallerDoes(t *testing.T) {
	const margin = 200 * time.Millisecond // to send the answer
	if shortest := min(Reserve, Release); StockDB+margin > shortest {
		t.Errorf("inventory gives its database %s, but checkout waits only %s", StockDB, shortest)
	}
	if ChargeDB+margin > Charge {
		t.Errorf("payments gives its database %s, but checkout waits only %s", ChargeDB, Charge)
	}
}
