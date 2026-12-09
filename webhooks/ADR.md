# ADR — `webhooks` module

- Status: accepted (2026-12-09)
- Full analysis and plan: [`docs/plans/webhooks/00-plano-geral.md`](../docs/plans/webhooks/00-plano-geral.md) (pt-BR)

## Context

Apps built with go-nitro need to tell their customers' systems that something happened (`invoice.paid`,
`order.created`). Doing it well takes more than an HTTP call: signatures the receiver can verify, retries over
hours, per-attempt history, replay, secret rotation and protection against endpoints that point at the internal
network (SSRF). Earlier in-house versions got these wrong (unsigned or `SHA256(payload||secret)` payloads, double
delivery between replicas, secrets returned by the API, IDOR on endpoint updates). Libraries found for Go cover
signing or one-shot delivery, not storage, history and tenants.

## Decisions

1. **Separate module.** `github.com/rodrigocelsius/go-nitro/webhooks/v2`, released with the rest of the
   repository. The SQL store lives in the `webhooks/sqlstore` submodule, so the core has no database driver.
2. **Standard Webhooks format.** Headers `webhook-id`, `webhook-timestamp`, `webhook-signature`; `v1` is
   HMAC-SHA256 over `id.timestamp.body` with a `whsec_` secret; `v1a` (Ed25519) is optional. Own implementation
   (`webhooks/signature`, no dependencies) checked against the specification's test vectors.
3. **Delivery through the store, no broker.** Publishing writes the message and one delivery row per subscribed
   endpoint (fan-out at publish time), inside the app's transaction when there is one (outbox). Dispatchers on
   any number of replicas reserve due rows with a lease taken by a conditional UPDATE, so each attempt runs once.
4. **Retry policy like Svix.** Immediately, then 5 s, 5 min, 30 min, 2 h, 5 h, 10 h, 10 h, with ±20 % jitter. Only
   2xx succeeds; 3xx is a failure (redirects are not followed); 410 disables the endpoint; 429/503 honor
   `Retry-After` up to the largest step; 15 s timeout. A per-endpoint circuit breaker spaces out new attempts
   after consecutive failures, and an endpoint failing for `DisableAfter` (5 days) is disabled.
5. **`webhooks/safehttp` is public.** The anti-SSRF client checks the *resolved* address in `Dialer.Control`
   (catches DNS rebinding) against the full IPv4/IPv6 special-purpose ranges, follows no redirects and bounds
   reads. `notify` and `billing` reuse it.
6. **Secrets shown once, sealed at rest.** `whsec_` + 24 random bytes, returned only on creation and rotation,
   stored with AES-256-GCM (HKDF key from `WEBHOOKS_SECRET`, endpoint id as associated data). After a rotation the
   previous secret keeps signing for 24 h (two signatures in the header).
7. **Tenant management API, guarded by the app.** `Mount` exposes endpoints, messages and attempts per tenant
   with `webhooks.read` / `webhooks.manage`; another tenant's ids answer 404. It requires `TenantOf` and
   `AuthorizeWith` (and panics without them), so the module does not import `identity`: `nitrogen install
   webhooks` generates both from `identity/authz` (amended in W4; W3 defaulted to `authz`). The consumer portal
   UI is left to the app.

## Consequences

- No new infrastructure: the app's database carries the outbox. Very high volumes should use a dedicated store
  (or a service such as Svix/Convoy); retention keeps the tables bounded.
- Delivery order is not guaranteed; receivers deduplicate by `webhook-id`.
- An outbound proxy bypasses the dial-time address check; then the proxy (e.g. smokescreen) must filter.
