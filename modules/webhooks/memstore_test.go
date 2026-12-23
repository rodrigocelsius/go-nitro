package webhooks_test

import (
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/webhookstest"
)

func TestMemoryStoreConformance(t *testing.T) {
	webhookstest.StoreSuite(t, func(t *testing.T) webhooks.Store { return webhooks.NewMemoryStore() })
}
