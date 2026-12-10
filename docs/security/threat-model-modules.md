# Threat model — identity, webhooks, notify and billing

**Scope:** an app generated with
`nitrogen new` → `install postgresql identity notify webhooks billing`. Each module is
also used on its own. Written in phase S1 of [`docs/plans/seguranca`](../plans/seguranca/README.md). The test
cases at the end (`T-…`) are implemented in S2/S3. The [report](2026-12-modules.md) links each one to its test.

References:

- OWASP ASVS 5.0;
- OWASP Webhook Security Cheat Sheet;
- OWASP SSRF Prevention Cheat Sheet;
- PCI DSS scope reduction: no card data in the app.

## 1. Data flow

```mermaid
flowchart LR
  subgraph Internet["Internet (untrusted)"]
    U[Browser / API client]
    AK[API key caller]
    PP[Payment provider<br/>Stripe · Asaas · Mercado Pago]
    WR[Customer webhook receivers]
    OA[OAuth / OIDC providers]
  end
  subgraph App["App process (trusted)"]
    ID[identity<br/>/auth, /admin]
    NT[notify<br/>/notifications, SSE]
    WH[webhooks<br/>/webhooks mgmt]
    BI[billing<br/>/billing, /admin/billing,<br/>/billing/webhooks/:provider]
    RD[(round / dispatchers)]
  end
  subgraph Infra["Infrastructure (trusted, separately secured)"]
    DB[(Postgres / SQLite)]
    RS[(Redis — optional)]
  end
  subgraph Channels["Delivery channels (semi-trusted)"]
    SMTP[SMTP]
    SMS[Twilio / WhatsApp]
    PUSH[FCM / Web Push]
    CHAT[Slack · Discord · Teams · Google Chat]
  end
  U -- "session cookie / bearer" --> ID & NT & WH & BI
  AK -- "API key" --> ID & WH & BI
  OA -- "callback (state, PKCE)" --> ID
  PP -- "signed / token webhook" --> BI
  BI -- "API calls (keys)" --> PP
  BI -- "OnEvent (outbox)" --> NT & WH
  ID -- "Mailer (auth.message)" --> NT
  NT --> SMTP & SMS & PUSH & CHAT
  WH -- "signed POST (safehttp)" --> WR
  ID & NT & WH & BI --- DB
  ID --- RS
  RD --- DB
```

### Trust boundaries

| # | Boundary | Crossed by | Controls |
|---|----------|------------|----------|
| TB1 | Internet → app routes | every HTTP request | sessions/API keys (identity), `authz` permissions per tenant, body limits, rate limits, `no-store` on sensitive responses |
| TB2 | Payment provider → `/billing/webhooks/:provider` | notifications | HMAC with timestamp (manual, Stripe, Mercado Pago `x-signature`) or token in constant time plus a lookup in the provider's API (Asaas, and Mercado Pago without a signature); unique event id; amount and currency must match |
| TB3 | App → customer URLs (webhook endpoints, chat targets, Web Push) | outgoing requests | `safehttp`: resolve-then-dial with an IP classifier, no redirects to private ranges, timeouts, response caps; `http://` only in development |
| TB4 | App → payment provider APIs | charges, refunds, lookups | TLS, keys from the environment only, idempotency keys, response size caps, errors never echo keys |
| TB5 | App → channels (SMTP, SMS, push, chat) | notifications | templates (text/HTML escaping), header injection checks, secrets sealed at rest |
| TB6 | App → database / Redis | every write | parameterized SQL, outbox in the same transaction, secrets sealed (webhook secrets, chat URLs, device tokens) |
| TB7 | Module → module (in-process) | `OnEvent`, `Mailer` | glue only in generated code (P2), events carry the owner, idempotency keys |

## 2. STRIDE

### Per component

| Component | Threat (STRIDE) | Mitigation | Tests |
|-----------|-----------------|------------|-------|
| identity: login, MFA, sessions | S: credential stuffing, MFA brute force. T: token tampering. R: account actions. I: user enumeration. D: hashing cost. E: role escalation via orgs/invitations | argon2id/bcrypt with limits; lockout and rate limits; refresh-token rotation with reuse detection; audit log; uniform answers; EdDSA/HS256 JWT with `kid`; `authz` per tenant | identity suite (F6) + T-01, T-02, T-16, T-23 |
| identity: API keys | S: key theft. E: a key used for sudo | hashed at rest, prefix shown once, scopes; `RequireSudo` refuses keys | T-03 |
| webhooks: management API | E/I: another tenant's endpoints (IDOR). T: mass assignment | tenant from session only; 404 for foreign ids; strict JSON binding | T-01, T-12 |
| webhooks: delivery | I/E: SSRF to metadata/internal services. D: slow or huge responses | `safehttp` (TB3); per-attempt timeout; response capped and discarded | T-05, T-06, T-19 |
| webhooks: inbound verification | S: forged events; replay | Standard Webhooks HMAC/Ed25519 with a 5-minute window; id dedup by the receiver | T-07 |
| notify: feed/SSE | I: another user's feed. D: SSE connection exhaustion | recipient from session; per-user stream caps; streams closed at shutdown and, within one heartbeat, when the session ends | T-01, T-20, T-24 |
| notify: templates | T: XSS in HTML e-mail and feed; CRLF in headers | `html/template` for HTML; header values checked for CR/LF; in-app text never rendered as HTML by the API | T-10, T-11 |
| notify: unsubscribe link | S: unsubscribing others; forging | HMAC token (`NOTIFY_SECRET`) bound to recipient and category | T-08 |
| notify: chat targets / Web Push | I/E: SSRF | `safehttp`, allow-listed hosts for chat providers, sealed at rest | T-05 |
| billing: owner API | E/I: IDOR on invoices; buying with someone else's coupon | owner from `WithOwnerOf` only; 404 for foreign ids; coupon guesses limited | T-01, T-14 |
| billing: provider webhooks | S/T: forged payment; replay; amount/currency mismatch; another account's event | TB2 controls; customer's provider must match; audit on mismatch | T-07 |
| billing: round | T: double charge (concurrent replicas). R: money actions | lease, `ClaimInvoice`, idempotency key per invoice × attempt, conditional updates; audit events with the actor | T-21 |
| billing: admin | E: support staff refunding/crediting | `billing.admin` + sudo; audited | T-03, T-15 |
| billing: entitlements | E: using pro features while suspended or after cancel | `Status` cache ≤ 30 s, `RequireActive`, plan limits checked per request | T-15 |
| billing: return URLs | S: open redirect via checkout success/cancel URL | must be under `BILLING_APP_URL` | T-05 |

### Per integration

| Flow | Threat | Mitigation | Tests |
|------|--------|------------|-------|
| billing event → webhooks → customer endpoint | data of another tenant in the payload; SSRF | `wh.Publish(ctx, e.OwnerID, …)` uses the event's owner; payload is the event's own data; delivery through `safehttp` | T-17 |
| identity e-mail → notify (`auth.message`) | reset/verification token in logs, in the delivery log API, or at rest | the token is only in the text body; notify's log mail sender is development-only; deliveries API lists metadata, not bodies; `auth.message` is `Sensitive()`: its data is sealed at rest with `NOTIFY_SECRET` (S2, F7) | T-16 |
| provider webhook → invoice paid → entitlement | a forged or short payment unlocks pro | TB2 controls; the paid amount must equal the invoice; entitlements read the stored status | T-07, T-15 |
| identity account disabled → notify feed/SSE, billing routes | a disabled account keeps a live stream or session | session revocation; the stream re-checks the session at every heartbeat (`notify.StreamCheck(id.SessionCheck)`, S2, F8); owner routes behind the identity middleware | T-24 |
| billing `trial_will_end`/`payment_failed` → notify e-mail | e-mail to the wrong customer | recipient from the stored customer of the event; idempotency key = event id | T-17 |

## 3. Secrets

| Secret | Module | Storage | Rotation | Impact if leaked |
|--------|--------|---------|----------|------------------|
| `IDENTITY_SECRET` | identity | env | possible: sessions and pending tokens are invalidated (users sign in again); with `IDENTITY_SIGNING_KEY` set, JWT keys are independent | forge tokens (with HS256 or a derived key), decrypt TOTP secrets: **critical** |
| `IDENTITY_SIGNING_KEY` | identity | env | add the new key, keep the old one published in JWKS until access tokens expire | forge access tokens: **critical** |
| OAuth client secrets | identity | env | at the IdP; no app state | impersonate the app at the IdP: high |
| `WEBHOOKS_SECRET` | webhooks | env | not rotatable in place: it seals endpoint secrets, so they become unreadable. Re-create the endpoints | decrypt endpoint secrets from a DB dump: high |
| Endpoint secrets (`whsec_…`) | webhooks | DB, sealed | per endpoint (`rotate-secret`, `RotationOverlap`) | forge deliveries to that receiver: medium |
| `WEBHOOKS_SIGNING_KEY` (Ed25519) | webhooks | env | publish the new public key; receivers update | forge deliveries to all receivers: high |
| `NOTIFY_SECRET` | notify | env | not rotatable in place: it seals chat URLs and device tokens and signs unsubscribe links | read chat webhooks/devices from a DB dump; forge unsubscribe links: medium |
| `SMTP_URL`, `TWILIO_AUTH_TOKEN`, `WHATSAPP_ACCESS_TOKEN`, FCM service account, `WEBPUSH_VAPID_PRIVATE_KEY` | notify | env | at the provider | send messages as the app (phishing): high |
| `BILLING_MANUAL_SECRET` | billing | env | change it and the signer together | mark invoices paid: **critical** |
| `STRIPE_SECRET_KEY`, `ASAAS_API_KEY`, `MERCADOPAGO_ACCESS_TOKEN` | billing | env | at the provider | charge or refund customers, read payment data: **critical** |
| `STRIPE_WEBHOOK_SECRET`, `ASAAS_WEBHOOK_TOKEN`, `MERCADOPAGO_WEBHOOK_SECRET` | billing | env | at the provider panel | forge notifications. Asaas and Mercado Pago are still confirmed through the API; Stripe is not: high for Stripe |
| `DATABASE_URL`, Redis URL | data | env | at the server | everything not sealed: **critical** |

Rules, checked in S3/S4:

- secrets come from the environment only;
- `.env` is never committed;
- generated `.env.example` files carry empty values;
- no secret appears in logs, errors or API responses (T-18);
- secrets are compared in constant time.

## 4. Prioritized test cases

Priority: P1 (money or account takeover), P2 (cross-tenant data or SSRF), P3 (abuse/DoS, hygiene).

| ID | P | Case | Phase |
|----|---|------|-------|
| T-01 | P1 | Authorization matrix: every route of the full app (`nitrogen routes`) × anonymous / member / admin / another tenant / API key. Another tenant's ids always 404 | S2 |
| T-02 | P1 | Identity regression: login lockout, MFA brute force, refresh reuse, password reset token single-use | S2 (identity suite) |
| T-03 | P1 | Sudo: money actions in billing admin and identity's sensitive routes refuse API keys and stale sessions | S2 |
| T-05 | P2 | SSRF corpus against `safehttp` and `ValidateURL`, and against billing return URLs: IPv4 decimal/octal/hex, IPv6 short forms, IPv4-mapped, NAT64, 6to4, Teredo, `0.0.0.0`, `[::]`, 169.254.169.254, `fd00:ec2::254`, userinfo, ports, redirects, DNS rebinding | S2 |
| T-06 | P2 | Redirect to a private address after a public first hop is refused | S2 |
| T-07 | P1 | Forged, stale, replayed, mismatched and foreign-account notifications: webhooks inbound verification and every billing provider | S2 (+B5/B6) |
| T-08 | P2 | Unsubscribe token: forged, or edited for another recipient, tenant or category (it does not expire by design: one-click unsubscribe links stay valid) | S2 |
| T-10 | P2 | XSS payloads through feed, e-mail HTML and invoice HTML | S2 |
| T-11 | P2 | CRLF in e-mail subject/recipient/name and in HTTP headers set from data | S2 |
| T-12 | P2 | Mass assignment: extra fields (`tenant_id`, `status`, `owner_id`, `secret`) in management bodies are ignored or refused | S2 |
| T-13 | P3 | Malformed/deep JSON and oversized bodies on every JSON route | S2 |
| T-14 | P1 | Business logic: plan ping-pong for credit, coupon over its limit, negative/huge usage, cancel/resume at the period edge, another owner's subscription | S2 |
| T-15 | P1 | Entitlements after `suspended`, after cancel at period end, after downgrade | S2 |
| T-16 | P1 | Identity reset e-mail through notify: the token is not logged, not exposed by the deliveries or feed APIs, and not kept readable at rest after delivery (the notification's data holds the rendered text) | S2 |
| T-17 | P2 | Billing event → webhooks: published to the event's owner only, payload has no other tenant's data | S2 |
| T-18 | P2 | Secrets never in logs or errors (provider keys, endpoint secrets, tokens) | S2/S3 |
| T-19 | P3 | Slow and huge responses from receivers and providers are cut off | S2 |
| T-20 | P3 | Limits: body, pagination, SSE connections, endpoints per tenant, sends per recipient, login/MFA/coupon attempts | S2 |
| T-21 | P1 | Races on Postgres with 16+ goroutines, `-race -count=50`: single webhook/notification delivery, single charge, coupon redemption, refresh rotation, MFA code reuse | S3 |
| T-22 | P2 | Fuzz: Standard Webhooks/HMAC verification, provider signature headers, IP classifier, `ValidateURL`, notify templates, unsubscribe token, invoice/proration invariants, money parsing | S3 |
| T-23 | P3 | Tools: govulncheck, gosec, staticcheck, licences, secret scanning | S3 |
| T-24 | P2 | Disabling an account cuts its sessions, its feed and its SSE streams | S2 |
