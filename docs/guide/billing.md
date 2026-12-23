# Billing (`billing`)

**Language:** [English](billing.md) · [Português](../pt/guide/billing.md)

Subscription billing for go-nitro apps:

- a plan catalog in code, with monthly/yearly prices, trials, features and limits;
- metered usage;
- invoices issued in arrears, with coupons, credits and one-off charges;
- collection through a payment provider, with retries (dunning) and suspension;
- entitlements that guard routes;
- an owner API, an operators' API and the providers' webhooks.

Money is always an `int64` in minor units (`49_00` is R$ 49,00). Card data never reaches the app: payment
pages are hosted by the provider. Example: [`examples/modules/billing`](../../examples/modules/billing/).

## Install

```bash
nitrogen install postgresql   # optional: billing in the database (bil_* tables)
nitrogen install identity     # optional: mounts /billing and /admin/billing behind sessions
nitrogen install notify       # optional: invoices, failed payments and trial ends by e-mail
nitrogen install webhooks     # optional: invoice.* and subscription.* to the owner's endpoints
nitrogen install billing --provider manual   # or stripe, asaas, mercadopago
```

It adds:

- `.env`: `BILLING_CURRENCY`, `BILLING_APP_URL`, `BILLING_DEVELOPMENT` and the provider's keys;
- a `Billing billing.Config` field in the config;
- `internal/billing/plans.go` (the catalog);
- `internal/billing/setup.go` (store, provider, routes, round);
- the `billing.Setup(…)` call in `cmd/server/main.go`.

With identity it declares `billing.read`, `billing.manage` and `billing.admin` in `internal/auth/roles.go`.
Grant read/manage to the roles that pay. Each provider's panel setup is in
[`billing/PROVIDERS.md`](../../modules/billing/PROVIDERS.md).

## Catalog

```go
var Plans = billing.Define(
    billing.Plan("free", billing.Default(), billing.Limits{"projects": 1}),
    billing.Plan("pro",
        billing.Monthly("BRL", 49_00), billing.Yearly("BRL", 490_00), billing.Trial(14),
        billing.Features("export"), billing.Limits{"projects": -1},           // -1: unlimited
        billing.Metered("api_calls", "call", billing.PerUnit("BRL", 1_000), // micros per unit
            billing.Included(10_000)),
    ),
)
```

The catalog is checked at boot. A new price creates a new price version; current subscriptions keep theirs
until they change plan.

Apps whose plans live in their database replace the catalog at run time with `b.SetPlans(ctx, plans)`. The new
catalog is validated and its prices synced before it takes effect, and an invalid one leaves the old in place. A
plan left out keeps its prices: its subscribers go on being billed, but nobody subscribes or changes to it. To
move a subscriber to a plan's new price, call `ChangePlan` with the same plan and interval: the period is
prorated as in any plan change.

## Wiring

```go
b, err := billing.New(cfg.Billing,
    billing.WithPlans(Plans),
    billing.WithProvider(&asaas.Provider{APIKey: os.Getenv("ASAAS_API_KEY"), WebhookToken: os.Getenv("ASAAS_WEBHOOK_TOKEN")}),
    billing.WithStore(sqlstore.New(db)),      // default: memory; sqlstore.Migrate(ctx, db) creates bil_*
    billing.WithOwnerOf(ownerOf),             // who pays: tenant (default) or account
    billing.WithHooks(billing.Hooks{OnEvent: onEvent}),
)
b.Mount(app, "/billing", billing.Use(id.Middleware()), billing.AuthorizeWith(authorize))
b.MountAdmin(app, "/admin/billing", billing.Use(id.Middleware()), billing.AuthorizeWith(authorize),
    billing.Sudo(id.RequireSudo()))
go b.Start(ctx) // the round (every BILLING_ROUND_INTERVAL) and event delivery
```

The **round** closes due periods, issues invoices, collects them and runs dunning. Any number of replicas can
run it:

- a lease admits one round at a time;
- each invoice is claimed before it is charged;
- each charge carries an idempotency key per invoice and attempt.

A customer is never charged twice. One owner's changes (subscribe, change plan, cancel, resume, coupon, invoice
now) also run one at a time: each locks the customer row first (`Store.LockOwner`), so a coupon raced from many
requests is redeemed once.

## Guarding routes

```go
app.Post("/projects", create, auth, b.RequireActive(), b.Within("projects", countProjects))
app.Get("/export", export, auth, b.Require("export"))
```

- `RequireActive` answers 402 `PAYMENT_REQUIRED` to suspended owners. A past-due owner keeps access while the
  retries run.
- `Require` answers 403 `PLAN_UPGRADE_REQUIRED`, naming a plan that has the feature.
- `Within` answers 403 `PLAN_LIMIT_REACHED`.

`b.Of(c)` returns the plan, features, limits and standing of the current owner, cached briefly.

## Usage

```go
recorded, err := b.RecordUsage(ctx, owner, "api_calls", 1_000, requestID) // milli-units; key: once only
```

- Quantities must be positive and are capped per call (`BILLING_MAX_USAGE`).
- A repeated key is ignored.
- A spend limit (`SetSpendLimit`) stops usage past it.

`b.Collect(ctx, owner, invoiceID)` charges an open invoice now with the saved payment method, instead of waiting
for the next retry (a "pay now" button after the card was updated). It answers the invoice as it ends up. It
refuses an invoice a round is already charging, and allows one attempt a minute per invoice.

## Routes

| Route | Permission |
|-------|------------|
| `GET /billing/plans` | public |
| `GET /billing`, `/billing/invoices[/:id]`, `/billing/usage` | `billing.read` |
| `POST /billing/subscription[/cancel\|/resume]` (`?preview=1` shows the charge), `PUT /billing/customer`, `POST /billing/coupon`, `/billing/payment-method`, `/billing/invoices/:id/pay` | `billing.manage` |
| `POST /billing/webhooks/:provider` | provider signature |
| `/admin/billing/*`: customers, spend limits, invoices, coupons, the round | `billing.admin` |
| `POST /admin/billing/…/credits`, `…/charges`, `…/mark-paid`, `…/void`, `…/refund`, `/admin/billing/coupons` | `billing.admin` + sudo, audited |
| `PUT /admin/billing/customers/:owner/status` (`SetCustomerStatus`: `active`, `past_due` or `suspended` by hand, outside dunning) | `billing.admin` + sudo, audited |

Another owner's invoice answers 404.

## Events

`OnEvent` receives these events at least once, after the commit. Make it idempotent by `Event.ID`.

- `invoice.finalized`, `invoice.paid`, `invoice.payment_failed`, `invoice.voided`;
- `subscription.created`, `.changed`, `.canceled`, `.trial_will_end`;
- `customer.status_changed`, `customer.spend_limit_reached`;
- `payment.refunded`;
- `billing.audit`.

The generated `setup.go` forwards them to notify and webhooks when those are installed.

## Security

- **Webhooks:**
  - every provider's notification is verified: an HMAC signature, or a token plus a lookup in the
    provider's API;
  - each event id is applied once;
  - a paid amount or currency that differs from the invoice is audited and ignored;
  - the body is capped at 256 KiB.
- **Redirects:** return URLs must be under `BILLING_APP_URL`; without it only development (`BILLING_DEVELOPMENT=true`) accepts a custom one.
- **Coupons:** after 10 failed codes per owner per hour, coupon codes are refused.
- **Admin:** money actions need sudo (a recent password confirmation; API keys never pass) and write an audit
  event.
- **Secrets:** provider keys come only from the environment and are never logged.
- **Development:** `BILLING_DEVELOPMENT=true` (the manual provider's `+pay`/`+fail` shortcuts) must be false
  in production.
- **Covered by:** `TestSecurityBusinessLogic` (plan ping-pong, coupons, period edges, entitlements after
  downgrade and suspension), `FuzzManualWebhook`, `stripe: FuzzWebhook`, `asaas: FuzzWebhook`,
  `mercadopago: FuzzVerify`, `domain: FuzzInvoice`, `FuzzProrateRoundTrip`, `sqlstore: TestRaceCoupons`,
  `TestRacePaymentNotifications`, `TestRaceRounds`, and the app suites of `examples/apps/saas`
  (`TestPaymentNotificationForgery`, `TestOpenRedirect`, `TestBillingEventsReachOnlyTheirOwner`,
  `TestBillingAdminAcrossTenants`).
