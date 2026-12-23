# AI.md — quick guide for coding agents

The contract is [`AGENTS.md`](AGENTS.md); recipes are in [`docs/ai/PLAYBOOK.en.md`](docs/ai/PLAYBOOK.en.md). This page is only the checklist.

## Defaults

- Generic "ORM / repository / data layer" → **BLinq** (`platform.Open` + `StoreOf` + `modelgen`). Another stack (GORM, sqlx, sqlc) is fine when the user names it.
- CRUD → `app.Resource` + `routes.go`; keep `main`/handlers/repos thin.
- Scaffold with the CLI: `nitrogen new` → `install` → `make:scaffold … --resource`.
- Auth: apps with users → `nitrogen install identity` (accounts, sessions, MFA, roles; [`docs/guide/identity.md`](docs/guide/identity.md)); otherwise `SetDefaultResourceMiddleware(JWT…)`. Never blanket `Public: true`.
- Webhooks: `nitrogen install webhooks` (after identity); declare event types in `internal/webhooks/events.go`, `wh.Publish` inside `db.InTx` (outbox); verify inbound with `webhooks.VerifyStandard`/`VerifyHMAC` ([`docs/guide/webhooks.md`](docs/guide/webhooks.md)). Never call receivers with a plain `http.Client`.
- Notifications: `nitrogen install notify` (after identity) + `nitrogen make:notification <type> --mail --inapp`; edit `internal/notify/templates/<type>/`, `n.Send(ctx, type, notify.To(userID), data, notify.Key(id))` inside `db.InTx` ([`docs/guide/notify.md`](docs/guide/notify.md)). Security mails are `notify.Required()`; never send e-mail with `net/smtp` from a use case.
- Billing: `nitrogen install billing --provider manual|stripe|asaas|mercadopago` (after identity, notify and webhooks to wire them); plans in `internal/billing/plans.go` (minor units, `int64`); guard routes with `b.Require("feature")`, `b.Within("projects", count)`, `b.RequireActive()`; `b.RecordUsage(ctx, owner, meter, milli, key)` ([`docs/guide/billing.md`](docs/guide/billing.md)). Never floats for money, never card data in the app.
- Multi-tenant: a `tenant_id` column auto-scopes the Resource (`make:scaffold … --tenant`); tenant comes from the JWT claim. `NoTenantScope` opts out.
- Conventions (do not configure): env via `NITRO_ENV`, plural paths, snake_case, trusted proxies, `app.CORS().ETag().Compress()` — see [`docs/guide/conventions.md`](docs/guide/conventions.md).
- Never keep `*nitro.Ctx` after the handler returns; use `c.Detach()` for goroutines.

## Before finishing

- [ ] `nitrogen doctor` and `go test ./...` pass
- [ ] Success responses use `c.OK` / `Parse`; errors use sentinels
- [ ] Migrations via `migrate:make`
- [ ] No hand-made folder trees the CLI already generates

Examples: `examples/apps/cli-shop` (CLI output), `examples/basics/conventions`, `examples/apps/cleanarch-blinq`, `examples/data/blinq-hello`, `examples/modules/*`, `examples/auth/jwt`, `examples/resource/tenant-scoped`. CLI: [`docs/guide/cli.md`](docs/guide/cli.md).
