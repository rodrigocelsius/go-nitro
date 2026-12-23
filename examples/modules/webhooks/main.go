// Webhooks example: a publisher (order API + webhooks management API +
// dispatcher) and a receiver that verifies the signatures.
//
// Publisher (messages in memory; NITRO_DB_DRIVER=sqlite DATABASE_URL=file:wh.db keeps them):
//
//	WEBHOOKS_SECRET=$(openssl rand -hex 32) WEBHOOKS_DEVELOPMENT=true \
//	TENANT_TOKENS=acme-token-0123456789:acme go run .
//
// Receiver, with the secret returned by POST /webhooks/endpoints:
//
//	PORT=8081 RECEIVER_SECRET=whsec_… go run . receiver
package main

import (
	"context"
	"log"
	"os"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
)

func main() {
	ctx := context.Background()
	app := nitro.New()
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	if len(os.Args) > 1 && os.Args[1] == "receiver" {
		Receiver(app, os.Getenv("RECEIVER_SECRET"), func(_ context.Context, ev map[string]any) {
			log.Printf("received %v: %v", ev["type"], ev["data"])
		})
		nitro.Ok(app.Listen(":" + port))
		return
	}

	cfg, err := nitro.ConfigOf[webhooks.Config]()
	if err != nil {
		log.Fatal(err)
	}
	opts := []webhooks.Option{webhooks.WithCatalog(Events)}
	if sqladapter.EnvDriver() != "" {
		db, err := sqladapter.OpenEnv(ctx)
		if err != nil {
			log.Fatal(err)
		}
		defer db.Close()
		if err := sqlstore.Migrate(ctx, db); err != nil {
			log.Fatal(err)
		}
		opts = append(opts, webhooks.WithStore(sqlstore.New(db)))
	}
	wh, err := webhooks.New(cfg, opts...)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		if err := wh.Start(ctx); err != nil {
			log.Printf("dispatcher: %v", err)
		}
	}()
	Routes(app, wh, ParseTenants(os.Getenv("TENANT_TOKENS")))
	nitro.Ok(app.Listen(":" + port))
}
