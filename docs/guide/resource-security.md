# Resource security

**Language:** [English](resource-security.md) · [Português](../pt/guide/resource-security.md)

Secure-by-default rules for `app.Resource`. See also [`resource-hooks.md`](resource-hooks.md) and AI playbook § R2b.

## Problem

`app.Resource` does **not** attach auth by itself. An unconfigured Resource exposes full CRUD (list/get/create/update/delete).

## Required pattern

```go
auth := nitro.NewAuth(nitro.AuthConfig{JWTSecret: secret}).WithMemoryStore()
app.AuthRoutes("/auth", auth)
app.SetDefaultResourceMiddleware(nitro.JWTMiddleware(auth.Provider()))

// Protected by default:
app.Resource("/api/catalog/albums", &model.Album{}, stores.Albums, &nitro.ResourceConfig{
    NoCache: true,
    // Public: false (default) → inherits JWT middleware
})

// Intentionally open (rare):
app.Resource("/api/public/ping-items", &model.Ping{}, store, &nitro.ResourceConfig{
    Public: true,
    Only:   []string{nitro.ActionList, nitro.ActionGet},
})
```

## Production guard

In `EnvProduction`, registering a Resource with **no** Middleware/Read/Write and **without** `Public: true` is a configuration error: `Listen` returns it and the app does not start.

Escape hatches (prefer avoiding them):

- `ResourceConfig.Public = true` — acknowledge open CRUD
- `Config.Security.AllowUnauthenticatedResources = true` — warn instead of refusing to start (ops opt-in)

Development: warning on stderr only.

## Ownership / tenant

`app.Resource` does **not** scope by owner or tenant by default. Close the IDOR gap:

1. Resolve tenant on every request (after JWT):

```go
app.Use(nitro.JWTMiddleware(auth.Provider()))
app.Use(nitro.TenantMiddleware(nitro.TenantConfig{Require: true}))
```

JWT access tokens include `tenant_id` when `User.TenantID` is set at login.
Header fallback: `X-Tenant-ID` is **off by default** (a client-supplied tenant is an IDOR). Opt in with `AllowHeader: &true` only for trusted internal callers or a gateway that overwrites the header.

2. Scope Resource CRUD — **automatic by convention** when the model has a `tenant_id` column (embed `nitro.TenantModel`, or `nitrogen make:scaffold Order … --tenant`):

```go
app.Resource(&Order{}, store) // list filter, get/update/delete check, create stamp
// opt out: &nitro.ResourceConfig{NoTenantScope: true}
// custom column/source: TenantScope: nitro.TenantFromCtx(), TenantColumn: "org_id"
```

Or use `OwnerCheck` for user-owned rows (Get/Update/Delete only — not List).

One `*ResourceConfig` may serve several Resources: it is copied, never changed.

3. Defense in depth — **Postgres row level security** keyed by the request tenant. `TenantMiddleware` puts the tenant in
   the request context (`nitro.TenantFrom(ctx)`), and `pgx.WithSetLocal` runs `set_config(…, true)` at the start of
   every transaction; statements outside `InTx` run in a short implicit transaction, so none runs without the setting.
   Safe with PgBouncer in transaction mode; the SELECT cache is partitioned by the setting.

```go
db, err := sqladapter.OpenEnv(ctx, sqladapter.WithSetLocal(func(ctx context.Context) map[string]string {
    return map[string]string{"app.tenant_id": nitro.TenantFrom(ctx)}
}))
```

```sql
ALTER TABLE orders ENABLE ROW LEVEL SECURITY;
ALTER TABLE orders FORCE ROW LEVEL SECURITY;   -- the table owner obeys it too
CREATE POLICY tenant ON orders
  USING      (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
  WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
```

   Connect the app with a role that is neither superuser nor `BYPASSRLS`. Keep `NULLIF`: on a pooled connection that
   has seen the setting, `current_setting(name, true)` returns `''` (not `NULL`) after the transaction ends. Without a
   tenant the policy fails closed (zero rows, writes refused). Other settings work the same way; the generic hook is
   `gateway.TxScope` (`gateway.WithTxScope`).

   Code that runs in a transaction opened without the tenant (a library hook such as identity's `OnEventTx`) switches
   it with `db.InScope`: the settings of the ctx apply for fn and the previous ones come back afterwards. Return every
   setting name from the `WithSetLocal` function, even empty, so the switch back clears it.

```go
err := db.InScope(nitro.WithTenant(ctx, e.TenantID), func(ctx context.Context) error {
    _, err := members.Insert(ctx, &m)
    return err
})
```

## Do / Don't

| Do | Don't |
|----|--------|
| `SetDefaultResourceMiddleware(JWT…)` once after AuthRoutes | `Public: true` on every Resource to silence warnings |
| `tenant_id` column (auto-scope) + `TenantMiddleware` / `OwnerCheck` | Assume list filters alone close IDOR |
| `readonly` / `computed` on privileged & denorm fields | Trust client JSON for `role`, `artist_name`, balances |

## Related

- Mass assignment: `readonly:"true"` / `computed:"true"` — [`models.md`](models.md)
- Business actions: Commands — [`business-resource.md`](business-resource.md)
- Audit notes: [`docs/security/AUDIT.md`](../security/AUDIT.md)
