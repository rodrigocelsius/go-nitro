package main

import (
	"context"

	nitrobilling "github.com/rodrigocelsius/go-nitro/billing/v2"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v2"
	"github.com/rodrigocelsius/go-nitro/identity/v2"
	nitronotify "github.com/rodrigocelsius/go-nitro/notify/v2"
	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
	nitrowh "github.com/rodrigocelsius/go-nitro/webhooks/v2"

	"github.com/rodrigocelsius/go-nitro/examples/v1/saas/v2/internal/auth"
	"github.com/rodrigocelsius/go-nitro/examples/v1/saas/v2/internal/billing"
	"github.com/rodrigocelsius/go-nitro/examples/v1/saas/v2/internal/config"
	"github.com/rodrigocelsius/go-nitro/examples/v1/saas/v2/internal/handler"
	"github.com/rodrigocelsius/go-nitro/examples/v1/saas/v2/internal/notify"
	"github.com/rodrigocelsius/go-nitro/examples/v1/saas/v2/internal/webhooks"
)

// server is the whole app: identity, notify, webhooks and billing wired as
// nitrogen install does it. main serves it; the security suites
// (security_*_test.go) attack it.
type server struct {
	app *nitro.App
	id  *identity.Identity
	ntf *nitronotify.Notify
	wh  *nitrowh.Webhooks
	b   *nitrobilling.Billing
}

func build(cfg config.Config, db *sqladapter.DB) *server {
	app := nitro.New(nitro.Config{Env: nitro.ParseEnv(cfg.Env), ServiceName: cfg.ServiceName})
	app.HealthCheck(nitro.NamedHealth("db", func() error {
		return db.Ping(context.Background())
	}))
	id := auth.SetupIdentity(app, cfg, db)
	ntf := notify.Setup(app, cfg, db, id.Middleware())  // pass ntf to your use cases for ntf.Send
	wh := webhooks.Setup(app, cfg, db, id.Middleware()) // pass wh to your use cases for wh.Publish
	b := billing.Setup(app, cfg, db, id, ntf, wh)       // pass b to your use cases (RecordUsage, Require)
	handler.Register(app)
	return &server{app: app, id: id, ntf: ntf, wh: wh, b: b}
}
