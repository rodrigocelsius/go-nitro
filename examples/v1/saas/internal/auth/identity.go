package auth

import (
	"context"
	"github.com/rodrigocelsius/go-nitro/examples/v1/saas/v2/internal/notify"
	"log"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v2"
	"github.com/rodrigocelsius/go-nitro/identity/sqlstore/v2"
	"github.com/rodrigocelsius/go-nitro/identity/v2"
	"github.com/rodrigocelsius/go-nitro/identity/v2/authz"
	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"

	"github.com/rodrigocelsius/go-nitro/examples/v1/saas/v2/internal/config"
)

// SetupIdentity creates the auth_* tables (idempotent), mounts /auth
// (accounts, sessions, MFA) and /admin/accounts, and makes every Resource
// require a session.
func SetupIdentity(app *nitro.App, cfg config.Config, db *sqladapter.DB) *identity.Identity {
	if err := sqlstore.Migrate(context.Background(), db); err != nil {
		log.Fatalf("identity: migrate: %v", err)
	}
	// NITRO_ENV=development relaxes the cookie for http://localhost.
	id, err := identity.New(cfg.Identity,
		identity.WithStore(sqlstore.New(db)),
		identity.WithAuthorizer(authz.MustNew(Perms, Roles)), identity.WithMailer(notify.AuthMailer),
		identity.WithOrganizations("owner"),
	)
	if err != nil {
		log.Fatalf("identity: %v", err)
	}
	notify.Sessions.Store(id) // feed streams end with their session
	id.Mount(app, "/auth")
	id.MountAdmin(app, "/admin", "users.manage")
	app.SetDefaultResourceMiddleware(id.Middleware())
	return id
}
