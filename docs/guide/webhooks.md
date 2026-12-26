# Webhooks (`webhooks`)

**Language:** [English](webhooks.md) · [Português](../pt/guide/webhooks.md)

Outgoing webhooks for go-nitro apps, compatible with [Standard Webhooks](https://www.standardwebhooks.com/):
an event catalog, `Publish` inside the app's transaction (outbox), a dispatcher with retries, backoff and a
circuit breaker that any number of replicas can run, signed deliveries (HMAC, optionally Ed25519), an SSRF-safe
HTTP client, secret rotation, endpoints disabled when they keep failing, a per-tenant management API, and
middlewares that verify **inbound** webhooks. Example: [`examples/modules/webhooks`](../../examples/modules/webhooks/).

Use it when your app notifies other systems. For very high volume (millions of messages a day) or a hosted
portal, a dedicated service (Svix, Convoy, Hook0) is the better fit; the payload format is the same.

## Install

```bash
nitrogen install postgresql   # optional: messages in the database (wh_* tables), published in your transactions
nitrogen install identity     # optional: mounts the management API behind sessions and permissions
nitrogen install webhooks
```

It adds `WEBHOOKS_SECRET` (random, only in `.env`) and `WEBHOOKS_DEVELOPMENT=true` (allows `http://` and local
receivers; `false` in `.env.example`), a `Webhooks webhooks.Config` field in the config, `internal/webhooks/`
(the catalog in `events.go`, `Setup` in `setup.go`) and the call in `cmd/server/main.go`. With identity it
declares `webhooks.read` and `webhooks.manage` in `internal/auth/roles.go` (`admin`'s `"*"` covers them).

## Wiring

```go
var Events = webhooks.Define(
    webhooks.Event("order.created", "An order was placed", Order{}), // example payload, shown by GET /event-types
    webhooks.Event("order.paid", "An order was paid", Order{}),
)

wh, err := webhooks.New(cfg.Webhooks,
    webhooks.WithCatalog(Events),
    webhooks.WithStore(sqlstore.New(db)), // default: memory
)
_ = sqlstore.Migrate(ctx, db)              // wh_* tables, idempotent
wh.Mount(app, "/webhooks", webhooks.Use(id.Middleware()),
    webhooks.TenantOf(tenantOf), webhooks.AuthorizeWith(authorize)) // see "Management API"
go wh.Start(ctx)                            // dispatcher: workers + maintenance

// in a use case, in the same transaction as the business change
err = db.InTx(ctx, func(ctx context.Context) error {
    if err := orders.Insert(ctx, o); err != nil {
        return err
    }
    _, err := wh.Publish(ctx, tenantID, "order.created", o, webhooks.Key(o.ID))
    return err
})
```

- **Outbox.** `Publish` inside `db.InTx` writes the message and its deliveries with the order: both commit or
  neither does. The dispatcher is woken after the commit.
- **Catalog.** Names are dotted lower case (`invoice.paid`); `New` refuses an invalid catalog and `Publish` an
  undeclared type. `webhook.test` is always declared (the test button).
- **Idempotency.** `webhooks.Key(k)` makes a repeated `Publish` (per tenant) return the first message.
- **Tenants.** Endpoints and messages belong to a tenant; a message goes to the tenant's active endpoints
  subscribed to its type. Single-tenant apps use `""`.

## Configuration

| Env | Default | Meaning |
|-----|---------|---------|
| `WEBHOOKS_SECRET` | — (required, ≥ 32 bytes) | Seals endpoint secrets at rest (AES-256-GCM, key by HKDF). Keep it stable |
| `WEBHOOKS_DEVELOPMENT` | `false` | Allows `http://` and private/loopback receivers. Never in production |
| `WEBHOOKS_WORKERS` | `4` | Concurrent deliveries per process |
| `WEBHOOKS_TIMEOUT` | `15s` | Per attempt (connect + response) |
| `WEBHOOKS_SCHEDULE` | `5s,5m,30m,2h,5h,10h,10h` | Wait before each retry, after an immediate first attempt |
| `WEBHOOKS_JITTER` | `0.2` | ± fraction applied to each wait (negative: none) |
| `WEBHOOKS_MAX_PAYLOAD` | `262144` | Largest payload `Publish` accepts |
| `WEBHOOKS_MAX_RESPONSE` | `4096` | Bytes of the receiver's answer kept in the attempt |
| `WEBHOOKS_MAX_ENDPOINTS` | `20` | Endpoints per tenant |
| `WEBHOOKS_DISABLE_AFTER` | `120h` | An endpoint failing for this long is disabled (`endpoint.disabled`, reason `failing`) |
| `WEBHOOKS_RETENTION` | `720h` | Messages and attempts older than this are deleted |
| `WEBHOOKS_ROTATION_OVERLAP` | `24h` | After a rotation the previous secret signs too |
| `WEBHOOKS_SIGNING_KEY` | — | `whsk_…` Ed25519 key: adds a `v1a` signature to every delivery |
| `WEBHOOKS_LEASE`, `WEBHOOKS_POLL_INTERVAL` | timeout + 30 s, `1s` | Delivery lease and idle polling |
| `WEBHOOKS_BREAKER_THRESHOLD`, `WEBHOOKS_BREAKER_COOLDOWN` | `5`, `30s` | Circuit breaker per endpoint |

## Deliveries

Each delivery is a `POST` with the JSON body `{"type", "timestamp", "data"}` and the headers `webhook-id` (the
message id, the same on every attempt: receivers deduplicate with it), `webhook-timestamp` and
`webhook-signature` (`v1,<base64 HMAC-SHA256 of id.timestamp.body>`, one per active secret, plus `v1a,…` with a
signing key).

- **Success** is any 2xx. Redirects are not followed. **410 Gone** disables the endpoint (reason `gone`). **429/503**
  with `Retry-After` are honored, capped at the largest step of the schedule. Anything else, a timeout or a
  network error is retried on the schedule; after the last step the delivery fails and `message.failed` is
  emitted.
- **Order** is not guaranteed (as with Svix and Stripe).
- **Replicas.** Each replica runs `Start`; deliveries are leased with a conditional `UPDATE`, so each is sent
  by one replica at a time. A replica that dies mid-delivery loses its lease, and another sends it.
- **Circuit breaker.** After `BreakerThreshold` failures in a row an endpoint's deliveries wait
  `BreakerCooldown` instead of piling up on it.

### Another shape for an endpoint

A receiver written for another provider may keep its code: declare a format, and the endpoint chooses it by name
(`format` in the management API). The signature is the same Standard Webhooks one, over the body that is sent.

```go
wh, _ := webhooks.New(cfg, webhooks.WithFormat("acme", webhooks.Format{
    Body:         renderAcme,                                         // func(ctx, *webhooks.Message) ([]byte, error)
    Events:       func(t string) bool { return acmeName(t) != "" },   // the others are not sent
    HeaderPrefix: "svix",                                             // svix-id, svix-timestamp, svix-signature too
}))
wh.CreateEndpoint(ctx, tenant, webhooks.EndpointInput{URL: u, Format: "acme"})
```

## Management API

`wh.Mount(app, "/webhooks", opts...)` serves, for the caller's tenant only (another tenant's ids answer 404):

| Route | Permission |
|-------|------------|
| `GET /event-types` (catalog and the `public_key` when set) | `webhooks.read` |
| `GET /endpoints` · `POST /endpoints {"url", "description", "event_types"}` | `webhooks.read` · `webhooks.manage` |
| `GET` · `PATCH` · `DELETE /endpoints/:id` | `webhooks.read` · `webhooks.manage` |
| `POST /endpoints/:id/rotate-secret` · `/enable` · `/disable` · `/test` | `webhooks.manage` |
| `POST /endpoints/:id/recover {"since"}` (sends again what failed since a date) | `webhooks.manage` |
| `GET /messages?event_type=&endpoint_id=&since=&cursor=&limit=` · `GET /messages/:id` (with deliveries) | `webhooks.read` |
| `GET /messages/:id/attempts` · `POST /messages/:id/resend {"endpoint_id"}` | `webhooks.read` · `webhooks.manage` |

The endpoint secret (`whsec_…`) is returned only by `POST /endpoints` and `rotate-secret`, with
`Cache-Control: no-store`; reads never show it. Lists of messages are newest first, with an opaque `next` cursor.

`Mount` requires `webhooks.TenantOf` (who the caller acts for) and `webhooks.AuthorizeWith` (whether it holds
`webhooks.read` / `webhooks.manage`), and panics without them: the module does not depend on identity, and no
API is served unguarded. `nitrogen install webhooks` generates them from identity:

```go
wh.Mount(app, "/webhooks", webhooks.Use(id.Middleware()), // the session, unless it is app-wide
    webhooks.TenantOf(func(c *nitro.Ctx) (string, error) {
        s, err := authz.From(c)
        if err != nil {
            return "", err
        }
        return s.TenantID, nil
    }),
    webhooks.AuthorizeWith(func(c *nitro.Ctx, perm string) error { return authz.Authorize(c, perm, nil) }),
)
```

Declare the permissions in the app's catalog: `authz.Resource("webhooks", "read", "manage")`. Without identity,
write both functions for your own authentication; the example maps API tokens to tenants.

Everything is also available in Go: `CreateEndpoint`, `Endpoints`, `UpdateEndpoint`, `DeleteEndpoint`,
`RotateSecret`, `EnableEndpoint`, `DisableEndpoint`, `SendTest`, `Messages`, `Message`, `Attempts`, `Resend`,
`Recover`.

## Receiving webhooks

```go
// Standard Webhooks (Svix, Clerk, Resend, another go-nitro app…)
app.Post("/hooks/partner", handle, webhooks.VerifyStandard(os.Getenv("PARTNER_SECRET")))
// Ed25519 (v1a), with the sender's public key
app.Post("/hooks/signed", handle, webhooks.VerifyStandardKey(os.Getenv("PARTNER_PUBLIC_KEY")))
// HMAC of the body in one header (GitHub, Shopify, …), hex or base64
app.Post("/hooks/github", handle, webhooks.VerifyHMAC("X-Hub-Signature-256", "sha256=", secret,
    webhooks.ReplayHeader("X-GitHub-Delivery")))
```

The middlewares read the raw body (`MaxBody`, default 1 MiB → 413), compare signatures in constant time,
refuse timestamps outside `Tolerance` (default 5 min) with 401 `SIGNATURE_INVALID`, and remember each id for
twice the tolerance: a replay answers 409 `WEBHOOK_REPLAYED`. Ids are remembered only after a valid signature.
`AlsoSecrets` accepts the sender's previous secret while it rotates; `RememberIn(store)` shares the memory
across replicas (any `webhooks.Store`, such as the SQL one). Without the rest of the module,
`signature.Verify` / `signature.VerifyEd25519` check a request in any framework.

## Secrets and keys

- Endpoint secrets are `whsec_` + 24 random bytes, sealed with AES-256-GCM (key derived from
  `WEBHOOKS_SECRET`, the endpoint id as associated data); shown once.
- **Rotation** (`rotate-secret`) returns a new secret; for `WEBHOOKS_ROTATION_OVERLAP` (24 h) deliveries carry two
  signatures, so receivers switch without losing messages.
- **Ed25519**: `signature.NewSigningKey()` returns `whsk_…` (set `WEBHOOKS_SIGNING_KEY`) and `whpk_…` (publish
  it; `wh.PublicKey()`, `GET /event-types`). Receivers then hold no secret that could forge messages.
- Changing `WEBHOOKS_SECRET` makes stored secrets unreadable: nothing is sent (deliveries wait, an error is
  logged) until it is restored or the endpoints are rotated.

## Hooks, telemetry and maintenance

`webhooks.WithHooks(webhooks.Hooks{OnEvent: func(ctx, n webhooks.Notice)})` receives `endpoint.created`,
`endpoint.updated`, `endpoint.deleted`, `endpoint.disabled` (with the reason), `endpoint.enabled`,
`secret.rotated` and `message.failed`, after their transaction commits. OpenTelemetry (through `adapters/otel`):
a `webhooks.attempt` span per attempt, and the metrics `webhooks.attempts{result}`,
`webhooks.attempt.latency_ms`, `webhooks.queue.delay_ms`, `webhooks.deliveries.pending` and
`webhooks.published{event_type}`. Logs carry ids and statuses, never secrets, payloads, URL query strings or the
receiver's answer. `Start` purges old messages every 10 minutes (`wh.Maintain(ctx)` runs one pass).

## Tests

`webhookstest.New(t, cfg)` builds a `Kit` (memory store, fake clock, no jitter, development mode); `Kit.Notices`
and `Kit.Last` show the events. `webhookstest.NewReceiver(t)` is an HTTP receiver with scripted answers
(`Respond`, `Default`, `Delay`) that records requests and checks their signatures (`Verify`). `wh.Flush(ctx)`
sends everything due now, so tests need no sleeps. `webhookstest.StoreSuite` checks a custom `Store`.

## Security checklist (OWASP)

Each item of the [OWASP guidance on webhooks](https://cheatsheetseries.owasp.org/cheatsheets/Webhook_Security_Cheat_Sheet.html)
and [SSRF prevention](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html),
with the test that covers it (`webhooks/` unless noted).

| Threat | Defense | Covered by |
|--------|---------|------------|
| SSRF to internal networks and cloud metadata | The **resolved** address is checked when dialing, on every attempt: loopback, RFC 1918, link-local, CGNAT, multicast, ULA, IPv4-mapped, NAT64, 6to4, Teredo, documentation ranges; HTTPS only outside development; no redirects; no proxy from the environment | `safehttp: TestIsPublic`, `FuzzIsPublic`, `TestClientRefusesPrivateAddresses`, `TestDNSRebinding`, `TestClientDoesNotFollowRedirects`, `TestClientRefusesPlainHTTP`, `TestClientIgnoresProxyEnvironment` |
| Malformed or hostile endpoint URLs | Strict parsing, no user info, fragment or control characters; IPv4 in non-canonical forms (`127.1`, `0x7f.0.0.1`, `0177.0.0.1`) refused; a blocked attempt records no resolved address | `safehttp: TestValidateURL`, `FuzzValidateURL`; `TestEndpointValidation` |
| Forged or replayed deliveries | HMAC over `id.timestamp.body` (Standard Webhooks vectors), timestamp per attempt; inbound tolerance and id memory | `signature: TestSpecVector`, `TestVerifyFailures`, `FuzzVerify`; `TestSignatureHeaderVerifiesWithSpecLibrary`, `TestVerifyStandard`, `TestVerifyStandardEndToEnd` |
| Receivers holding a forging secret | Optional Ed25519 (`v1a`) | `signature: TestEd25519`, `FuzzVerifyEd25519`; `TestEd25519EndToEnd` |
| Secret leakage | Sealed at rest, bound to the endpoint; shown once with `no-store`; never in logs; rotation with overlap | `TestSealer`, `TestManagementAPI`, `TestLogsCarryNoSecretsOrBodies`, `TestSecretRotation`, `TestWrongMasterSecretSendsNothing` |
| Cross-tenant access (IDOR) | Every route filters by the caller's tenant; route × role × tenant matrix | `TestManagementAPIMatrix`, `TestMountWithoutIdentity`, `TestMountRequiresAuth`; `examples/modules/webhooks` |
| Duplicate delivery across replicas | Leases by conditional `UPDATE`; N dispatchers over one store | `TestConcurrentDispatchers`, `sqlstore: TestDispatchersOnPostgres`, `StoreSuite/ClaimConcurrently` |
| Lost messages on rollback / crash | Outbox in the app's transaction; expired leases are claimable again | `TestPublishFollowsTheAppTransaction`, `sqlstore: TestOutboxRollback`, `StoreSuite/Claim` |
| Slow or huge answers from receivers | Timeout, bounded read, breaker, honored `Retry-After` with a cap | `TestResponseIsBounded`, `TestResponseRules`, `TestBreaker`, `TestParseRetryAfter` |
| Abusive publishers | Payload limit, endpoints per tenant, declared types only | `TestPublishValidation`, `TestEndpointValidation`, `TestIdempotencyAndFanOut` |
| Dead receivers | Disabled after `DisableAfter` of failures or on 410; `message.failed` | `TestAutoDisable`, `TestResponseRules`, `TestSchedule` |
| Header injection | Fixed headers; description and URL validated | `TestEndpointValidation`, `safehttp: TestValidateURL` |
| Unbounded storage | Retention of messages, attempts and remembered ids | `TestRetention`, `StoreSuite/DeleteAndPurge`, `StoreSuite/Remember` |
| SSRF and tenant isolation in an app with the four modules | Every entry point and delivery checked end to end, on SQLite and Postgres | `examples/apps/saas: TestSSRFEntryPoints`, `TestSSRFDelivery`, `TestAuthorizationMatrix`, `TestBillingEventsReachOnlyTheirOwner`, `TestSlowAndHugeReceivers` |
