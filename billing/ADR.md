# ADR — `billing` module

- Status: accepted (2026-12-09)
- Full analysis and plan: [`docs/plans/billing/00-plano-geral.md`](../docs/plans/billing/00-plano-geral.md) (pt-BR)

## Context

SaaS apps charge their customers: plans with features and limits, monthly or yearly, trials, upgrades,
metered usage, coupons, invoices, retries when a card fails, and Brazilian payment methods (PIX, boleto). The
options are a hosted platform (Stripe Billing, Lago, Kill Bill), which means another service and its data
model, or hand-written code. `pgharbor/modules/billing` already holds a tested billing service (customers,
prices, subscriptions, usage, invoices, coupons, credits, dunning, Stripe and manual providers). This module
ports it into a library.

## Decisions

1. **Separate module** `github.com/rodrigocelsius/go-nitro/billing/v2`; the SQL store in `billing/sqlstore`;
   providers in subpackages that only use `net/http`.
2. **Port of pgharbor as a library.** The domain (`billing/domain`) and the use cases are ported; the service,
   its own API token, protobuf events and NATS are dropped. The app calls `billing.New` and mounts the routes.
3. **Integers only.** Money is `int64` in minor units, with ISO 4217 exponents (JPY 0, KWD 3). Metered unit
   prices are micros (millionths of the major unit). Quantities are milli-units. Every product goes through
   `big.Int` and reports `ErrOverflow`. Rounding is half away from zero, once per line.
4. **Monthly and yearly**, anchored on the first period's day (a subscription started on the 31st bills on the
   last day of shorter months). A catalog of plans in code (`Define`/`Plan`) with features and limits
   (entitlements) and middlewares `Require`, `Within`, `RequireActive`.
5. **The owner** of a customer is a tenant or an account (`Config.Owner`); the HTTP routes take it from the
   session only.
6. **Providers** only use `net/http`: manual and Stripe; Asaas and Mercado Pago, whose webhook verification is
   weak, confirm every payment through their API, and the amount and currency must match the invoice.
7. **Out of scope:** NF-e/NFS-e, taxes and PDF. The `invoice.finalized` event is the hook for an issuer.
8. **Billing in arrears**, as in pgharbor: one invoice at the end of each period, with the period's recurring
   amount and usage. A plan change charges or credits the elapsed part on the same invoice; canceling now
   credits the unused part.
9. **Events through an outbox** (`bil_events`), written with the change and delivered to `Hooks.OnEvent` at
   least once after the commit. `nitrogen install billing` links them to notify and webhooks.
10. **No double charge.** A round runs under a lease (`bil_locks`); each collection claims the invoice with a
    conditional update; providers get an idempotency key per invoice × attempt; status changes are conditional
    on the previous status; webhook event ids are stored once (`bil_provider_events`).

## Port from pgharbor

| pgharbor | go-nitro | Changes |
| --- | --- | --- |
| `internal/domain/billing/billing.go` | `billing/domain/{money,types,rules}.go` | Any ISO 4217 currency with its exponent; amounts via `big.Int` with overflow errors; `Error` with HTTP status and code; owner id instead of external id; validation rejects control characters. |
| `internal/domain/billing/invoice.go` | `billing/domain/rules.go` | Quantities in milli-units (`int64`, was `float64`); yearly interval and anchored periods; negative charges leave a balance as credit; retry days configurable. |
| `internal/domain/billing/spend.go` | `billing/domain/rules.go` | `PeriodAmount` skips recurring items while trialing. |
| `internal/usecase/billing/ports.go` | `billing/store.go`, `billing/provider.go` | Conditional `UpdateInvoice` and `RedeemCoupon`, `ClaimInvoice`, outbox and lock methods; the provider takes the raw request (`WebhookRequest`) and returns the event id, amount and currency, and gains `PaymentURL` and `Refund`. |
| `internal/usecase/billing/{service,subscriptions,invoices}.go` | `billing/*.go` | Plans from the catalog (prices synced at boot, versioned); one subscription per customer by plan and interval; previews; resume; trial notice; events as JSON to `Hooks.OnEvent`. |
| `internal/adapter/postgres/store.go` | `billing/sqlstore` | BLinq on Postgres and SQLite, `bil_*` tables. |
| `internal/adapter/provider/{manual,stripe}.go` | `billing/manual`, `billing/stripe` | Webhook HMAC of the manual provider over the raw body; Stripe signature tolerance, refunds and the customer portal. |
| `internal/handler`, `server`, `pkg/client`, outbox/NATS | `billing/http.go` | Routes mounted in the app behind its session (`Mount`, `MountAdmin`); no client SDK or own server. |

## Consequences

- The app's database holds the billing tables; backups and migrations follow the app's.
- Charging in arrears means the first paid invoice comes at the end of the first period (or the trial): apps
  that need payment up front use `AddCharge` + `InvoiceNow` at sign-up.
- Providers that change their APIs only affect their subpackage; contract tests run against fake servers.
