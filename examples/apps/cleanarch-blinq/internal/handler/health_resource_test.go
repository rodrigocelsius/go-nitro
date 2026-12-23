package handler_test

import (
	"testing"

	nitro "github.com/rodrigocelsius/go-nitro/v3"

	"github.com/rodrigocelsius/go-nitro/examples/apps/cleanarch-blinq/v3/internal/handler"
)

func TestHealth(t *testing.T) {
	app := nitro.New()
	app.Get("/health", handler.Health)
	tc := nitro.NewTestClient(app)
	resp := tc.Get(t, "/health")
	tc.AssertStatus(t, resp, 200)
}
