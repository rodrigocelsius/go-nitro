package main

import (
	"context"
	"crypto/subtle"
	"strings"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Events is the catalog: Publish refuses anything else.
var Events = webhooks.Define(
	webhooks.Event("order.created", "An order was placed", Order{ID: "ord_1", Total: 4200}),
	webhooks.Event("order.paid", "An order was paid", Order{ID: "ord_1", Total: 4200, Paid: true}),
)

// Order is the business object the events carry.
type Order struct {
	ID    string `json:"id"`
	Total int    `json:"total"` // cents
	Paid  bool   `json:"paid"`
}

// Tenants maps API tokens to tenants. A stand-in for identity: with it,
// Mount takes the tenant and the permissions from the session instead.
type Tenants map[string]string

// ParseTenants reads "token:tenant,token:tenant".
func ParseTenants(s string) Tenants {
	t := Tenants{}
	for _, pair := range strings.Split(s, ",") {
		if tok, tenant, ok := strings.Cut(strings.TrimSpace(pair), ":"); ok && len(tok) >= 16 && tenant != "" {
			t[tok] = tenant
		}
	}
	return t
}

// tenant returns the caller's tenant from "Authorization: Bearer <token>".
func (t Tenants) tenant(c *nitro.Ctx) (string, error) {
	got, ok := strings.CutPrefix(c.Header("Authorization"), "Bearer ")
	if !ok {
		return "", webhooks.ErrUnauthenticated
	}
	for tok, tenant := range t {
		if subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1 {
			return tenant, nil
		}
	}
	return "", webhooks.ErrUnauthenticated
}

// Routes mounts the webhooks management API at /webhooks and a small order
// API that publishes events.
func Routes(app *nitro.App, wh *webhooks.Webhooks, tenants Tenants) {
	wh.Mount(app, "/webhooks",
		webhooks.TenantOf(tenants.tenant),
		// Every token may read and manage its tenant's webhooks.
		webhooks.AuthorizeWith(func(c *nitro.Ctx, _ string) error {
			_, err := tenants.tenant(c)
			return err
		}))

	var mu sync.Mutex
	orders := map[string]*Order{}
	app.Post("/orders", func(c *nitro.Ctx) error {
		tenant, err := tenants.tenant(c)
		if err != nil {
			return err
		}
		o, err := nitro.Parse[Order](c)
		if err != nil || o.Total <= 0 {
			return webhooks.ErrInvalidInput
		}
		o.ID = "ord_" + time.Now().UTC().Format("150405.000000")
		mu.Lock()
		orders[tenant+"/"+o.ID] = &o
		mu.Unlock()
		// With a SQL store, call Publish inside db.InTx: the message commits
		// or rolls back with the order (outbox).
		if _, err := wh.Publish(c.Context(), tenant, "order.created", o, webhooks.Key(o.ID)); err != nil {
			return err
		}
		return c.Created(o)
	})
	app.Post("/orders/:id/pay", func(c *nitro.Ctx) error {
		tenant, err := tenants.tenant(c)
		if err != nil {
			return err
		}
		mu.Lock()
		o, ok := orders[tenant+"/"+c.Param("id")]
		if ok {
			o.Paid = true
		}
		mu.Unlock()
		if !ok {
			return webhooks.ErrNotFound
		}
		if _, err := wh.Publish(c.Context(), tenant, "order.paid", o, webhooks.Key(o.ID+"/paid")); err != nil {
			return err
		}
		return c.OK(o)
	})
}

// Receiver is the other side: an app that accepts only webhooks signed
// with secret (the whsec_… returned when the endpoint was created),
// each id once.
func Receiver(app *nitro.App, secret string, got func(ctx context.Context, event map[string]any), opts ...webhooks.VerifyOption) {
	app.Post("/hooks/orders", func(c *nitro.Ctx) error {
		ev, err := nitro.Parse[map[string]any](c)
		if err != nil {
			return webhooks.ErrInvalidInput
		}
		got(c.Context(), ev)
		return c.NoContent()
	}, webhooks.VerifyStandard(secret, opts...))
}
