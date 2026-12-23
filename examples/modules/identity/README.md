# identity

Accounts, sessions, MFA, roles and an owner policy with the [`identity`](../../../docs/guide/identity.md) module.

- Roles: `admin` (everything, only with a second factor), `editor` (`products.*`), `viewer` (`products.read`).
- `authz.ResourceGuard("products")` maps each Product route to a permission; `authz.Policy` lets editors change
  only their own products (update, delete and the `publish` command).
- `MountAdmin` serves `/admin/accounts` to callers with `users.manage`.
- Accounts in memory, or in SQLite with `NITRO_DB_DRIVER=sqlite`.

```bash
IDENTITY_SECRET=$(openssl rand -hex 32) ADMIN_EMAIL=me@example.com go run .
# accounts in SQLite
NITRO_DB_DRIVER=sqlite DATABASE_URL=file:identity.db IDENTITY_SECRET=… go run .
go test .
```

```bash
curl -X POST -H 'content-type: application/json' localhost:8080/auth/register -d '{"email":"ana@example.com","password":"correct horse battery"}'
# the verification link is in the log (no SMTP_URL)
curl -X POST -H 'content-type: application/json' localhost:8080/auth/verify-email -d '{"token":"…"}'
curl -X POST -H 'content-type: application/json' localhost:8080/auth/login -d '{"email":"ana@example.com","password":"correct horse battery","mode":"token"}'
curl -H "Authorization: Bearer …" localhost:8080/products
```

New accounts get `viewer`; the one registered with `ADMIN_EMAIL` gets `admin`, which counts only after it turns
on TOTP (`POST /auth/mfa/totp`) and signs in with a code.
