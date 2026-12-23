package webhooks

import (
	"context"
	"log"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/sqlstore/v3"
	nitrowh "github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"

	"github.com/rodrigocelsius/go-nitro/examples/apps/saas/v3/internal/config"
)

// Setup builds the webhooks and starts the dispatcher (retries with backoff,
// signed with Standard Webhooks). Call wh.Publish from the use cases.
// Messages and deliveries live in the wh_* tables (created here, idempotent):
// wh.Publish inside db.InTx is committed or rolled back with the business
// change (outbox).
func Setup(app *nitro.App, cfg config.Config, db *sqladapter.DB, auth nitro.Handler) *nitrowh.Webhooks {
	if err := sqlstore.Migrate(context.Background(), db); err != nil {
		log.Fatalf("webhooks: migrate: %v", err)
	}
	wh, err := nitrowh.New(cfg.Webhooks, nitrowh.WithCatalog(Events), nitrowh.WithStore(sqlstore.New(db)))
	if err != nil {
		log.Fatalf("webhooks: %v", err)
	}
	// Per-tenant management API (endpoints, secrets, messages, resend),
	// behind the session: the tenant and webhooks.read / webhooks.manage
	// come from identity's authz.
	wh.Mount(app, "/webhooks", nitrowh.Use(auth),
		nitrowh.TenantOf(func(c *nitro.Ctx) (string, error) {
			s, err := authz.From(c)
			if err != nil {
				return "", err
			}
			return s.TenantID, nil
		}),
		nitrowh.AuthorizeWith(func(c *nitro.Ctx, perm string) error { return authz.Authorize(c, perm, nil) }),
	)
	go func() {
		if err := wh.Start(context.Background()); err != nil {
			log.Printf("webhooks: dispatcher: %v", err)
		}
	}()
	return wh
}
