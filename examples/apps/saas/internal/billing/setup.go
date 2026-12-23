package billing

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/rodrigocelsius/go-nitro/modules/billing/sqlstore/v3"
	nitrobilling "github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/manual"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
	nitrowh "github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"

	"github.com/rodrigocelsius/go-nitro/examples/apps/saas/v3/internal/config"
)

// Setup builds billing, mounts its routes and starts the round (closing
// periods, issuing invoices, collecting, dunning) and the event delivery.
// Billing lives in the bil_* tables (created here, idempotent).
func Setup(app *nitro.App, cfg config.Config, db *sqladapter.DB, id *identity.Identity, ntf *nitronotify.Notify, wh *nitrowh.Webhooks) *nitrobilling.Billing {
	if err := sqlstore.Migrate(context.Background(), db); err != nil {
		log.Fatalf("billing: migrate: %v", err)
	}
	provider := &manual.Provider{Secret: os.Getenv("BILLING_MANUAL_SECRET"), Development: cfg.Billing.Development}
	var b *nitrobilling.Billing
	b, err := nitrobilling.New(cfg.Billing,
		nitrobilling.WithPlans(Plans),
		nitrobilling.WithProvider(provider),
		nitrobilling.WithStore(sqlstore.New(db)),
		nitrobilling.WithOwnerOf(ownerOf(cfg)),
		nitrobilling.WithHooks(nitrobilling.Hooks{OnEvent: func(ctx context.Context, e nitrobilling.Event) error {
			return onEvent(ctx, b, ntf, wh, e)
		}}))
	if err != nil {
		log.Fatalf("billing: %v", err)
	}
	// The owner's billing (plan, subscription, invoices, payment method) and
	// the operators' (customers, credits, refunds…): permissions from
	// identity's authz; money actions need a recent password confirmation.
	authorize := nitrobilling.AuthorizeWith(func(c *nitro.Ctx, perm string) error { return authz.Authorize(c, perm, nil) })
	b.Mount(app, "/billing", nitrobilling.Use(id.Middleware()), authorize,
		nitrobilling.CustomerOf(func(c *nitro.Ctx) (nitrobilling.CustomerInput, error) {
			p := identity.PrincipalFrom(c)
			if p == nil {
				return nitrobilling.CustomerInput{}, nitrobilling.ErrUnauthenticated
			}
			return nitrobilling.CustomerInput{Name: p.Email, Email: p.Email}, nil
		}))
	b.MountAdmin(app, "/admin/billing", nitrobilling.Use(id.Middleware()), authorize, nitrobilling.Sudo(id.RequireSudo()),
		nitrobilling.ActorOf(func(c *nitro.Ctx) string {
			if p := identity.PrincipalFrom(c); p != nil {
				return "account:" + p.AccountID
			}
			return "admin"
		}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		defer stop()
		if err := b.Start(ctx); err != nil {
			log.Printf("billing: %v", err)
		}
	}()
	return b
}

// ownerOf pays per tenant (BILLING_OWNER=tenant, the default) or per
// account (BILLING_OWNER=account).
func ownerOf(cfg config.Config) func(c *nitro.Ctx) (string, error) {
	return func(c *nitro.Ctx) (string, error) {
		p := identity.PrincipalFrom(c)
		if p == nil {
			return "", nitrobilling.ErrUnauthenticated
		}
		if cfg.Billing.Owner == nitrobilling.OwnerAccount {
			return p.AccountID, nil
		}
		return p.TenantID, nil
	}
}

// onEvent forwards billing's events (delivered at least once, after the
// commit) to the customer by e-mail and to the owner's webhook endpoints.
func onEvent(ctx context.Context, b *nitrobilling.Billing, ntf *nitronotify.Notify, wh *nitrowh.Webhooks, e nitrobilling.Event) error {
	switch e.Type {
	case nitrobilling.EventInvoiceFinalized, nitrobilling.EventInvoicePaid, nitrobilling.EventInvoicePaymentFailed,
		nitrobilling.EventSubscriptionCreated, nitrobilling.EventSubscriptionChanged, nitrobilling.EventSubscriptionCanceled:
		if _, err := wh.Publish(ctx, e.OwnerID, e.Type, e.Data, nitrowh.Key(e.ID)); err != nil {
			return err
		}
	}
	mail := map[string]string{
		nitrobilling.EventInvoiceFinalized:     "billing.invoice",
		nitrobilling.EventInvoicePaymentFailed: "billing.payment_failed",
		nitrobilling.EventTrialWillEnd:         "billing.trial_ending",
	}[e.Type]
	if mail == "" {
		return nil
	}
	c, err := b.Store().Customer(ctx, e.CustomerID)
	if err != nil || c.Email == "" {
		return err
	}
	var data map[string]any
	if err := json.Unmarshal(e.Data, &data); err != nil {
		return err
	}
	_, err = ntf.Send(ctx, mail, []nitronotify.Recipient{{ID: c.OwnerID, Email: c.Email, Name: c.Name}}, data,
		nitronotify.Key(e.ID))
	return err
}
