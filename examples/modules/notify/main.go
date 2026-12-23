// Notify example: identity accounts, a feed with live stream (SSE),
// preferences and e-mails, and identity's own e-mails (verification,
// password reset) delivered by notify.
//
//	IDENTITY_SECRET=$(openssl rand -hex 32) NOTIFY_SECRET=$(openssl rand -hex 32) \
//	IDENTITY_APP_URL=http://localhost:8080 NOTIFY_APP_URL=http://localhost:8080 \
//	NITRO_ENV=development go run .
//
// Without SMTP_URL e-mails are written to the log; NITRO_DB_DRIVER=sqlite
// DATABASE_URL=file:notify.db keeps accounts and notifications.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	idsql "github.com/rodrigocelsius/go-nitro/modules/identity/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	ntfsql "github.com/rodrigocelsius/go-nitro/modules/notify/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	idCfg, err := nitro.ConfigOf[identity.Config]()
	if err != nil {
		log.Fatal(err)
	}
	cfg, err := nitro.ConfigOf[notify.Config]()
	if err != nil {
		log.Fatal(err)
	}
	sender, err := cfg.MailSender()
	if err != nil {
		log.Fatal(err)
	}
	var n *notify.Notify
	idOpts := []identity.Option{identity.WithMailer(AuthMailer(&n))}
	nOpts := []notify.Option{notify.WithTypes(Types), notify.WithMail(sender)}
	if sqladapter.EnvDriver() != "" {
		db, err := sqladapter.OpenEnv(ctx)
		if err != nil {
			log.Fatal(err)
		}
		defer db.Close()
		if err := idsql.Migrate(ctx, db); err != nil {
			log.Fatal(err)
		}
		if err := ntfsql.Migrate(ctx, db); err != nil {
			log.Fatal(err)
		}
		idOpts = append(idOpts, identity.WithStore(idsql.New(db)))
		nOpts = append(nOpts, notify.WithStore(ntfsql.New(db)))
	}
	id, err := identity.New(idCfg, idOpts...)
	if err != nil {
		log.Fatal(err)
	}
	n, err = notify.New(cfg, append(nOpts, notify.WithResolver(Accounts{ID: id}))...)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		if err := n.Start(ctx); err != nil {
			log.Printf("dispatcher: %v", err)
		}
	}()
	// Feed streams end at the signal, so shutdown does not wait for them.
	go func() { <-ctx.Done(); n.CloseStreams() }()

	app := nitro.New()
	Routes(app, id, n)
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	nitro.Ok(app.Listen(":" + port))
}
