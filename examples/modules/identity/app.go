package main

import (
	"context"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Product belongs to the account that created it.
type Product struct {
	nitro.Model
	Name    string `json:"name" validate:"required"`
	OwnerID string `json:"owner_id"`
	Status  string `json:"status"`
}

// Perms is the permission catalog; publish is a Resource command.
var Perms = authz.Define(
	authz.Resource("products", "read", "create", "update", "delete", "publish"),
	authz.Resource("users", "manage"),
)

// Roles: admin can do everything (with a second factor), editors manage
// products, viewers read them.
var Roles = authz.Roles{
	"admin":  {"*"},
	"editor": {"products.*"},
	"viewer": {"products.read"},
}

// NewAuthorizer validates the catalog and registers the owner policy:
// editors change their own products, admins any.
func NewAuthorizer() *authz.Authorizer {
	az := authz.MustNew(Perms, Roles, authz.MFARoles("admin"))
	authz.Policy(az, []string{"products.update", "products.delete", "products.publish"},
		func(_ context.Context, s *authz.Subject, p *Product) bool {
			return s.HasRole("admin") || (s.Can("products.update") && p.OwnerID == s.ID)
		})
	return az
}

// Routes mounts /auth, /admin/accounts and /products on app.
func Routes(app *nitro.App, id *identity.Identity, products *nitro.MemoryRepository[Product]) {
	id.Mount(app, "/auth")
	id.MountAdmin(app, "/admin", "users.manage")
	app.SetDefaultResourceMiddleware(id.Middleware())

	app.Resource(&Product{}, nitro.AdaptRepo(products), &nitro.ResourceConfig{
		NoCache:    true,
		Middleware: []nitro.Handler{authz.ResourceGuard("products")},
		BeforeCreate: func(ctx context.Context, e any) error {
			s, err := authz.FromContext(ctx)
			if err != nil {
				return err
			}
			p := e.(*Product)
			p.OwnerID, p.Status = s.ID, "draft"
			return nil
		},
		BeforeUpdate: func(ctx context.Context, e any) error { return authz.AuthorizeContext(ctx, "products.update", e) },
		BeforeDelete: func(ctx context.Context, id any) error {
			p, err := products.FindByID(ctx, id)
			if err != nil {
				return err
			}
			return authz.AuthorizeContext(ctx, "products.delete", p)
		},
		Commands: nitro.Commands(
			nitro.Cmd("publish", func(ctx context.Context, id string) (*Product, error) {
				p, err := products.FindByID(ctx, id)
				if err != nil {
					return nil, err
				}
				if err := authz.AuthorizeContext(ctx, "products.publish", p); err != nil {
					return nil, err
				}
				p.Status = "published"
				return p, products.Update(ctx, p)
			}),
		),
	})
}
