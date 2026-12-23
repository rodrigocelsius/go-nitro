// Billing example: identity accounts paying for themselves (B2C), a free
// and a pro plan, routes guarded by the plan (a feature and a limit), and
// the manual provider: invoices are settled by a signed notification.
//
//	IDENTITY_SECRET=$(openssl rand -hex 32) BILLING_MANUAL_SECRET=$(openssl rand -hex 32) \
//	IDENTITY_APP_URL=http://localhost:8080 BILLING_APP_URL=http://localhost:8080 \
//	BILLING_OWNER=account NITRO_ENV=development go run .
//
// NITRO_DB_DRIVER=sqlite DATABASE_URL=file:billing.db keeps accounts and billing.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	billsql "github.com/rodrigocelsius/go-nitro/modules/billing/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/manual"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	idsql "github.com/rodrigocelsius/go-nitro/modules/identity/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	idCfg, err := nitro.ConfigOf[identity.Config]()
	if err != nil {
		log.Fatal(err)
	}
	cfg, err := nitro.ConfigOf[billing.Config]()
	if err != nil {
		log.Fatal(err)
	}
	var idOpts []identity.Option
	bOpts := []billing.Option{billing.WithProvider(&manual.Provider{Secret: os.Getenv("BILLING_MANUAL_SECRET")})}
	if sqladapter.EnvDriver() != "" {
		db, err := sqladapter.OpenEnv(ctx)
		if err != nil {
			log.Fatal(err)
		}
		defer db.Close()
		if err := idsql.Migrate(ctx, db); err != nil {
			log.Fatal(err)
		}
		if err := billsql.Migrate(ctx, db); err != nil {
			log.Fatal(err)
		}
		idOpts = append(idOpts, identity.WithStore(idsql.New(db)))
		bOpts = append(bOpts, billing.WithStore(billsql.New(db)))
	}
	id, err := identity.New(idCfg, idOpts...)
	if err != nil {
		log.Fatal(err)
	}
	b, err := New(cfg, bOpts...)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		if err := b.Start(ctx); err != nil {
			log.Printf("billing: %v", err)
		}
	}()

	app := nitro.New()
	Routes(app, id, b, NewProjects())
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	nitro.Ok(app.Listen(":" + port))
}
