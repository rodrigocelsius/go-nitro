package identity

import (
	"errors"
	"strings"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// MountAdmin mounts account administration under prefix for callers that
// hold perm (a permission of the app's catalog, e.g. "users.manage"):
//
//	GET    /accounts?email=…          find an account
//	GET    /accounts/:id              account, roles and tenants
//	POST   /accounts/:id/roles        {"role", "tenant_id"}
//	DELETE /accounts/:id/roles/:role  ?tenant_id=
//	POST   /accounts/:id/disable      POST /accounts/:id/enable
//
// A caller with an active tenant administers that tenant only: it sees the
// accounts that belong to it (others answer 404) and changes roles in it.
// Disabling and enabling need a caller without tenant. Nobody hands out a
// role that grants more than they hold (authz.Authorizer.Covers). It
// panics without WithAuthorizer or with an undeclared perm.
func (id *Identity) MountAdmin(app *nitro.App, prefix, perm string) {
	if id.az == nil {
		panic("identity: MountAdmin needs WithAuthorizer")
	}
	if !id.az.Permissions().Has(perm) {
		panic("identity: MountAdmin permission " + perm + " is not defined")
	}
	prefix = "/" + strings.Trim(prefix, "/")
	if prefix == "/" {
		prefix = ""
	}
	g := app.Group(prefix, id.sessionOnly(), authz.Can(perm))
	g.Get("/accounts", id.handle(id.hAdminFind))
	g.Get("/accounts/:id", id.handle(id.hAdminGet))
	g.Post("/accounts/:id/roles", id.handle(id.hAdminAssign))
	g.Delete("/accounts/:id/roles/:role", id.handle(id.hAdminUnassign))
	g.Post("/accounts/:id/disable", id.handle(id.hAdminStatus(StatusDisabled)))
	g.Post("/accounts/:id/enable", id.handle(id.hAdminStatus(StatusActive)))
}

// visible reports whether the caller may see a: always for a global
// caller, otherwise only accounts of the caller's tenant.
func (id *Identity) visible(c *nitro.Ctx, s *authz.Subject, a *Account) error {
	if s.TenantID == "" || s.Bypass() {
		return nil
	}
	ok, err := id.IsMember(c.Context(), a, s.TenantID)
	if err != nil {
		return internal(err)
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// adminTenant is the tenant an admin request acts on: a tenant caller is
// pinned to its tenant ("" means its tenant, another one is refused).
func adminTenant(s *authz.Subject, requested string) (string, error) {
	if s.TenantID == "" || s.Bypass() {
		return requested, nil
	}
	if requested != "" && requested != s.TenantID {
		return "", ErrForbidden
	}
	return s.TenantID, nil
}

func (id *Identity) adminTarget(c *nitro.Ctx) (*authz.Subject, *Account, error) {
	s, err := authz.From(c)
	if err != nil {
		return nil, nil, err
	}
	a, err := id.store.AccountByID(c.Context(), c.Param("id"))
	if errors.Is(err, ErrRecordNotFound) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, internal(err)
	}
	return s, a, id.visible(c, s, a)
}

func (id *Identity) adminView(c *nitro.Ctx, s *authz.Subject, a *Account, tenant string) error {
	roles, err := id.RolesOf(c.Context(), a.ID, tenant)
	if err != nil {
		return err
	}
	tenants := []string{s.TenantID}
	if s.TenantID == "" || s.Bypass() {
		if tenants, err = id.TenantsOf(c.Context(), a.ID); err != nil {
			return err
		}
	}
	return c.OK(nitro.Map{"account": accountView(a, roles), "tenant_id": tenant, "tenants": tenants})
}

func (id *Identity) hAdminFind(c *nitro.Ctx) error {
	s, err := authz.From(c)
	if err != nil {
		return err
	}
	a, err := id.AccountByEmail(c.Context(), c.Query("email"))
	if err != nil {
		return err
	}
	if err := id.visible(c, s, a); err != nil {
		return err
	}
	tenant, err := adminTenant(s, strings.Clone(c.Query("tenant_id")))
	if err != nil {
		return err
	}
	return id.adminView(c, s, a, tenant)
}

func (id *Identity) hAdminGet(c *nitro.Ctx) error {
	s, a, err := id.adminTarget(c)
	if err != nil {
		return err
	}
	tenant, err := adminTenant(s, strings.Clone(c.Query("tenant_id")))
	if err != nil {
		return err
	}
	return id.adminView(c, s, a, tenant)
}

// adminRole checks a role change: known role, tenant in scope, no
// escalation.
func (id *Identity) adminRole(s *authz.Subject, role, requested string) (string, error) {
	tenant, err := adminTenant(s, requested)
	if err != nil {
		return "", err
	}
	if err := id.checkRole(role, tenant); err != nil {
		return "", err
	}
	if !id.az.Covers(s, role) {
		return "", ErrForbidden
	}
	return tenant, nil
}

func (id *Identity) hAdminAssign(c *nitro.Ctx) error {
	s, a, err := id.adminTarget(c)
	if err != nil {
		return err
	}
	// Handing out a role (up to "*") needs a recent password confirmation.
	if _, err := id.requireSudo(c.Context(), PrincipalFrom(c)); err != nil {
		return err
	}
	in, err := bind[struct {
		Role     string `json:"role"`
		TenantID string `json:"tenant_id"`
	}](c)
	if err != nil {
		return err
	}
	tenant, err := id.adminRole(s, in.Role, in.TenantID)
	if err != nil {
		return err
	}
	if err := id.AssignRole(c.Context(), a.ID, in.Role, tenant); err != nil {
		return err
	}
	return id.adminView(c, s, a, tenant)
}

func (id *Identity) hAdminUnassign(c *nitro.Ctx) error {
	s, a, err := id.adminTarget(c)
	if err != nil {
		return err
	}
	role := strings.Clone(c.Param("role"))
	tenant, err := id.adminRole(s, role, strings.Clone(c.Query("tenant_id")))
	if err != nil {
		return err
	}
	if err := id.UnassignRole(c.Context(), a.ID, role, tenant); err != nil {
		return err
	}
	return id.adminView(c, s, a, tenant)
}

func (id *Identity) hAdminStatus(st AccountStatus) nitro.Handler {
	return func(c *nitro.Ctx) error {
		s, a, err := id.adminTarget(c)
		if err != nil {
			return err
		}
		if s.TenantID != "" && !s.Bypass() {
			return ErrForbidden // an account spans tenants: global callers only
		}
		if a.ID == s.ID && st == StatusDisabled {
			return invalidInput("you cannot disable your own account")
		}
		if err := id.setStatus(c.Context(), a.ID, st); err != nil {
			return err
		}
		a, err = id.store.AccountByID(c.Context(), a.ID)
		if err != nil {
			return internal(err)
		}
		return id.adminView(c, s, a, "")
	}
}
