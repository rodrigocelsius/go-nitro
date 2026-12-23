// Identity example: accounts, sessions, MFA, roles and an owner policy.
//
// Run (accounts in memory; e-mails, with their links, go to the log):
//
//	IDENTITY_SECRET=$(openssl rand -hex 32) go run .
//
// Keep accounts in SQLite instead:
//
//	NITRO_DB_DRIVER=sqlite DATABASE_URL=file:identity.db IDENTITY_SECRET=… go run .
//
// The first account registered with ADMIN_EMAIL gets the admin role, which
// only counts once that account signs in with a second factor (TOTP).
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"os"
	"strings"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

func main() {
	ctx := context.Background()
	cfg, err := identity.ConfigFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	if cfg.Secret == "" {
		// Development only: a random secret per run, so sessions and TOTP
		// secrets do not survive a restart. Set IDENTITY_SECRET anywhere else.
		log.Print("IDENTITY_SECRET unset: development mode with a throwaway secret")
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		cfg.Secret, cfg.Development = hex.EncodeToString(b), true
	}
	opts := []identity.Option{identity.WithAuthorizer(NewAuthorizer())}
	if sqladapter.EnvDriver() != "" {
		db, err := sqladapter.OpenEnv(ctx)
		if err != nil {
			log.Fatal(err)
		}
		defer db.Close()
		if err := sqlstore.Migrate(ctx, db); err != nil {
			log.Fatal(err)
		}
		opts = append(opts, identity.WithStore(sqlstore.New(db)))
	}
	var id *identity.Identity
	opts = append(opts, identity.WithHooks(identity.Hooks{
		OnRegister: func(ctx context.Context, a *identity.Account) error {
			if admin := os.Getenv("ADMIN_EMAIL"); admin != "" && strings.EqualFold(a.Email, admin) {
				return id.AssignRole(ctx, a.ID, "admin", "")
			}
			return id.AssignRole(ctx, a.ID, "viewer", "")
		},
	}))
	id, err = identity.New(cfg, opts...)
	if err != nil {
		log.Fatal(err)
	}

	app := nitro.New()
	Routes(app, id, nitro.NewMemoryRepo[Product]())
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	nitro.Ok(app.Listen(":" + port))
}
