package notify_test

import (
	"testing"

	"github.com/rodrigocelsius/go-nitro/notify/v2"
	"github.com/rodrigocelsius/go-nitro/notify/v2/notifytest"
)

func TestMemoryStoreConformance(t *testing.T) {
	notifytest.StoreSuite(t, func(t *testing.T) notify.Store { return notify.NewMemoryStore() })
}
