package billing_test

import (
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/billingtest"
)

func TestMemoryStore(t *testing.T) {
	billingtest.StoreSuite(t, func(*testing.T) billing.Store { return billing.NewMemoryStore() })
}
