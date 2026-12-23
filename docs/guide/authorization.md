# Authorization (`identity/authz`)

**Language:** [English](authorization.md) · [Português](../pt/guide/authorization.md)

Declare permissions and roles once; check them on routes, on Resources and on single records.
The package lives in the `identity` module (`github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz`) but does not
depend on it: it reads the caller from `c.Claims()`, so it works behind `identity`, `nitro.JWTMiddleware` or any
middleware that fills the same request values.

## Permissions and roles

```go
var Perms = authz.Define(
    authz.Resource("products", "read", "create", "update", "delete", "publish"),
    authz.Resource("orders", "read", "refund"),
    authz.Resource("users", "manage"),
)

var Roles = authz.Roles{
    "admin":   {"*"},                                  // everything
    "manager": {"products.*", "orders.read", "users.manage"},
    "seller":  {"products.read", "products.create", "orders.read"},
}

az, err := authz.New(Perms, Roles,
    authz.BypassRoles("super_admin"), // passes every check, policies included
    authz.MFARoles("admin"),          // only counts in a second-factor session
)
```

- A permission is `resource.action`. A role may grant `resource.*` (every action of the resource) or `*`.
- `authz.New` fails at boot when a role grants a permission that is not declared, a name is malformed or an
  `MFARoles` role does not exist. A typo never turns into a silent 403 at run time.
- Checks ask for the permission itself: `Can("products.*")` needs a `products.*` or `*` grant, not every
  `products` action one by one.
- Roles are resolved once per role combination and cached. `az.SetRoles(roles)` replaces the definitions at run
  time (roles edited by customers and loaded from your database), validated like `New`.

## Routes

```go
app.Use(az.Middleware()) // or identity.WithAuthorizer(az), or authz.SetDefault(az)

api := app.Group("/api", id.Middleware())
api.Post("/reports/export", h.Export, authz.Can("reports.export"))
api.Get("/billing", h.Billing, authz.CanAny("billing.read", "admin.*"))
api.Post("/payouts", h.Payout, authz.CanAll("payouts.create", "payouts.approve"), authz.RequireMFA())
```

| Situation | Status | `code` |
|-----------|--------|--------|
| No claims on the request | 401 | `UNAUTHENTICATED` |
| Permission missing | 403 | `FORBIDDEN` |
| `RequireMFA` without a second factor | 403 | `MFA_REQUIRED` |
| Permission not declared, or no Authorizer on the request | 500 | — (fails closed) |

In a handler, `authz.From(c)` returns the `*authz.Subject`: `ID`, `Email`, `TenantID`, `Roles`, `AMR`, and
`Can`, `CanAny`, `CanAll`, `HasRole`, `Bypass`, `MFA`, `Permissions()` (effective permissions, expanded).

## Resources

`ResourceGuard` maps each Resource route to a permission, through the `Middleware` slot that `ResourceConfig`
already has:

```go
app.Resource(&Product{}, repo, nitro.ResourceConfig{
    Middleware: []nitro.Handler{id.Middleware(), authz.ResourceGuard("products")},
    Commands:   nitro.Commands(nitro.Cmd("publish", svc.Publish)),
})
```

| Route | Permission |
|-------|------------|
| `GET`/`HEAD` (list, get, `/queries/…`) | `products.read` |
| `POST /products` | `products.create` |
| `PUT`/`PATCH /products/:id` | `products.update` |
| `DELETE /products/:id` | `products.delete` |
| `POST /products/:id/publish` (item command) | `products.publish` |
| `POST /products/archive` (collection command) | `products.archive` |

Declare every command as an action of the resource. An item command that is not declared answers 500; a
collection command that is not declared is checked as `create`.

## Per-record policies

A policy decides a permission for one type of record, so it can combine roles with ownership or state:

```go
authz.Policy(az, []string{"products.update", "products.delete"},
    func(ctx context.Context, s *authz.Subject, p *Product) bool {
        return s.Can("products.update") && (p.OwnerID == s.ID || s.HasRole("manager"))
    })

// in a handler
if err := authz.Authorize(c, "products.update", product); err != nil {
    return err // 403
}

// in Resource hooks and commands (the request is reachable from ctx)
nitro.ResourceConfig{
    BeforeUpdate: func(ctx context.Context, e any) error { return authz.AuthorizeContext(ctx, "products.update", e) },
    BeforeCreate: func(ctx context.Context, e any) error {
        s, err := authz.FromContext(ctx)
        if err != nil {
            return err
        }
        e.(*Product).OwnerID = s.ID
        return nil
    },
}
```

The decision for `perm` on `obj` is, in order: bypass roles pass; an `Engine` (below) decides when set; a policy
registered for the type of `obj` and `perm` decides; otherwise the roles do. A policy returning `true` can allow
an owner who lacks the role permission: write the role check into the policy when you want both. `Policy`
panics on an undeclared or wildcard permission.

To hide records from listings rather than refuse them, keep using `OwnerCheck` and `TenantScope` on the Resource
(see [resource-security.md](resource-security.md)).

## Tenants

With `identity`, roles are assigned per account, globally or in a tenant:

```go
id.AssignRole(ctx, accountID, "manager", "acme")   // manager in tenant acme only
id.AssignRole(ctx, accountID, "seller", "")        // seller everywhere
```

- A session has one active tenant. Its roles are the global ones plus the ones of that tenant; the access token
  carries them with the tenant (`tid`) and the account's authorization version (`azv`).
- `POST /auth/tenant {"tenant_id": "acme"}` switches the active tenant (`""` returns to global roles only). The
  account must belong to the tenant, or the answer is 403. Membership is the account's own `TenantID` or any role
  in the tenant; set `Hooks.TenantMember` when your app keeps memberships itself (organizations). Token sessions
  get a new access token in the response; cookie sessions keep the tenant on the session.
- `nitro.TenantModel` Resources are scoped by the token's tenant, so a record of another tenant answers 404.
- Changing roles bumps `azv`. A token issued before the change uses the new roles at its next request: at once
  in the process that made the change, within `SessionCacheTTL` (15 s by default) in the others.
- Roles marked `authz.MFARoles` (or listed in `IDENTITY_MFA_REQUIRED_ROLES`) count only in sessions authenticated
  with a second factor (`amr` with `otp`, `mfa`, `webauthn`, …): elsewhere they are left out of the token, of
  `/auth/me` and of the checks. Users turn TOTP on at `POST /auth/mfa/totp` ([identity.md](identity.md#mfa-totp)).

`GET /auth/me` returns the active `tenant_id`, the roles and, with an Authorizer, the effective `permissions`.

## Administration

```go
id.MountAdmin(app, "/admin", "users.manage")
```

| Route | Action |
|-------|--------|
| `GET /admin/accounts?email=…` | find an account |
| `GET /admin/accounts/:id` | account, roles (`?tenant_id=`) and tenants |
| `POST /admin/accounts/:id/roles` | `{"role", "tenant_id"}` |
| `DELETE /admin/accounts/:id/roles/:role` | `?tenant_id=` |
| `POST /admin/accounts/:id/disable`, `/enable` | global callers only |

- Callers need the permission you name (`users.manage` here) in their active tenant.
- A caller with an active tenant administers that tenant only: accounts outside it answer 404, other tenants 403.
- Nobody hands out a role that grants more than they hold (`az.Covers`); bypass roles need a bypass caller.
- Role changes, tenant switches and status changes are audit events (`role_assigned`, `role_unassigned`,
  `tenant_switched`, …) with the tenant.

## External engines

`authz.WithEngine(e)` hands every decision (after bypass roles) to an implementation of

```go
type Engine interface {
    Can(ctx context.Context, s *authz.Subject, perm string, obj any) (bool, error)
}
```

for Casbin, OpenFGA, SpiceDB or Cerbos. The middlewares, `ResourceGuard` and `Authorize` stay the same.

### Casbin

The `identity/authz/casbinauthz` submodule (`go get github.com/rodrigocelsius/go-nitro/modules/identity/authz/casbinauthz/v3`)
is that engine over a `casbin.IEnforcer`:

```go
e, _ := casbinauthz.NewEnforcer(gormadapter) // casbinauthz.DefaultModel; nil adapter: in memory
e.AddPolicy("editor", "*", "posts", "*")              // (sub, dom, obj, act)
e.AddPolicy("auditor", tenantID, "reports", "export") // only in one tenant
e.AddGroupingPolicy("chief", "editor", tenantID)      // role inheritance per tenant
if err := casbinauthz.Validate(e, perms); err != nil { // exact obj.act must be declared
    log.Fatal(err)
}
az := authz.MustNew(perms, roles, authz.WithEngine(casbinauthz.New(e)))
```

`posts.write` becomes `(sub, tenant, "posts", "write")`, asked once per role of the Subject and once for its id,
so policies can name the roles identity assigns or single accounts. `DefaultModel` is RBAC with domains (`*` as
domain or action matches any; the object uses `keyMatch`). Bypass roles never reach Casbin; subjects with explicit
permissions (API keys) keep exactly those. Other models: `casbinauthz.WithRequest(func(name, s, res, act, obj) []any)`
builds the request, e.g. with an owner taken from `obj`. Use a synchronized enforcer when policies change at run time.

## Without `identity`

```go
app.Use(az.Middleware())
api := app.Group("/api", nitro.JWTMiddleware(provider)) // fills c.Claims(): sub, roles, tenant
api.Get("/products", h.List, authz.Can("products.read"))
```

The Subject's roles come from the token. `RequireMFA` reads the `amr` request value (`c.Set("amr", []string{…})`)
when your middleware provides it.
