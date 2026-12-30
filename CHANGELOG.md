# Changelog

All notable changes to Nitro will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added

- identity: `SetMemberRoleFor` makes a role the only role of a member on the application's authority, in one step that
  keeps the last owner, completing `InviteFor` / `RevokeInvitationFor` / `RemoveMemberFor`.
- identity: `ListOrgs` pages through every live organization for a platform administrator's console, through the optional
  `OrgLister` store extension (memory and sqlstore have it).
- identity: `Config.PreviousSecrets` (`IDENTITY_PREVIOUS_SECRETS`) rotates the master secret without signing anyone out
  or losing second factors; `VerifierConfig.PreviousSecrets` does the same for other services, and `ResealMFA` re-encrypts
  an account's TOTP secret under the current one.
- identity/sso, identity/saml: a connection can be set from the provider's metadata document (`idp_metadata`,
  `saml.Protocol.ParseMetadata`), holds several signing certificates while the provider rotates them
  (`sso.ParseCertificates`), and `Assertion.Attributes` has every attribute. `saml.Protocol.EmailOptional` leaves the
  e-mail to the caller.
- Webhooks: `WithFormat` declares another shape for deliveries (body, events and header prefix), and an endpoint
  chooses it with `Format`, for receivers written for another provider. Migration `00002_endpoint_format`.

### Fixed

- identity: `POST /oauth/exchange` exists without OAuth providers, so token-mode single sign-on can finish.

## [3.0.0] - 2026-12-24

Import paths change and duplicate names are gone; routes, JSON, tables and variables stay. `nitrogen upgrade` does the
mechanical part. Guide: [`docs/guide/migration-v3.md`](docs/guide/migration-v3.md).

### Security

- Resource: `Roles(…)` was ignored on Commands without `:id` (`nitro.Cmd("purge", func(ctx) …).Roles("admin")`), so
  anyone who reached the route could run them. Present in every 2.x release. Roles are now checked for every Command, before it runs.
- Resource: `app.Resource` changed the `*ResourceConfig` it received. Two Resources sharing one config also shared the
  cache prefix, and with `SetCache` the second could answer rows of the first. The config is now copied.

### Changed (breaking)

- Go 1.27 or newer is required (was 1.26).
- The public API is the root package, `go-nitro/v3` (was `go-nitro/pkg/v2`).
- `domain`, `ports`, `usecases`, `queue`, `scheduler`, `resilience`, `pkg/uuid` and `pkg/convert` are packages of one
  module, `go-nitro/core/v3`, with no dependencies.
- `identity`, `notify`, `webhooks`, `billing` and `storage` live under `go-nitro/modules/`.
- `ResourceConfig.OwnerCheck`, `ResourceConfig.TenantScope` and `TenantFromCtx` use `*nitro.Ctx`.
- `Cmd`, `Q`, `Rules` and `When` report a wrong function as a configuration error (`app.Err()`, `Listen`) instead of
  panicking, or of mounting a broken route.
- A repository failure while a Command loads its entity answers 500; it answered 404.
- `RecoverMiddleware` and `CheckLeaks` take an optional argument, replacing their second variants.

### Added

- `app.Run(addr…)`: `Listen` for `main`, on `PORT` or `:8080`, printing the error and exiting.
- `nitro.On`, `nitro.OnSaved` and `nitro.Owner`: typed Resource hooks, without type assertions.
- `nitro.ServiceUnavailable`, `nitro.ValidationError`, `nitro.ValidationFailedError`; `c.FloatE`.
- CLI: `nitrogen upgrade [--dir] [--dry-run]` moves an app from v2 to v3.
- `internal/tools/modsync` generates the `require`/`replace` lines of every module; CI checks them.
- Portuguese versions of nine guides; guides of the architecture and of this migration.

### Removed

- Duplicate `Ctx` methods: `BindJSON`, `QueryIntDefault`, `QueryFloat64Default`, `QueryBool`, `QueryInt`,
  `QueryFloat64`, `IP`, `Fasthttp`, `OKOrNil`.
- `nitro.RecoverMiddlewareWithDebug`, `CheckLeaksWithTimeout`, `GoroutineCount`, `Contains`, `OKOrNil`,
  `DomainHandler`; `App.*Domain` and `App.EnableMetrics`.
- Modules without users: `data/repository`, `adapters/log`, `codegen/router`, `internal/stress`.
- Examples `db-linq` (legacy copy of `db-blinq`) and `sql-tx` (covered by `data/transactions`).

### Fixed

- SQLite: single write statements join the same queue as transactions. Under load they could wait past `busy_timeout`
  and fail with "database is locked" (seen in the webhook dispatcher).
- CLI: the generated Dockerfiles used `golang:1.25`, older than the framework accepts, and did not build.
- Queue: `Stop` on a queue whose broker never answered left the reconnection loop running, which could connect later.
- Docs: examples with `c.Next()`, `nitro.SecurityMiddleware`, `StandaloneCSRFTokenHandler` and other names that do not
  exist.

The entries below were on `main` after 2.4.6 and ship with this version.

### Added

- billing: `SetCustomerStatus(ctx, owner, status, actor)` and `PUT /admin/billing/customers/:owner/status` (sudo)
  change a customer's standing by hand (an operator suspends outside dunning or lifts it), with
  `customer.status_changed` and an audit event.
- blinq/field: `EqFold(text)`, equality ignoring case (`ILIKE` with `%` and `_` escaped), for e-mails and slugs.
- data/adapter/pgx, sqladapter: `Store.Upsert(ctx, row, conflict, updates…)` inserts a model row or updates the
  existing one on the conflict columns (no updates = `DO NOTHING`), with entity defaults as in `Insert`.
- data/gateway: `Gateway.InScope` (and `sqladapter.DB.InScope`) switches an open transaction to the `TxScope` settings
  of a ctx and back, for hooks running in a transaction opened without the tenant; `TxScope.Switch`, implemented by
  `pgx.WithSetLocal`.
- data/adapter/sql: `DB.RunExclusive` runs fn under a transaction advisory lock (one replica at a time, works through
  PgBouncer) and `DB.Call` runs a database function by validated name.
- identity: `InviteFor`, `RevokeInvitationFor` and `RemoveMemberFor` act on the application's authority (no
  session or permission check), for apps that authorize membership changes with their own per-user permissions.
- blinq/field: `EqCol`, `NeqCol`, `LtCol`, `LteCol`, `GtCol`, `GteCol` compare two columns of the same row
  (`Registered.LtCol(Capacity.Ref())`), in the SQL and memory providers.
- data/adapter/sql: `DB.LockTx(ctx, names…)` takes blocking transaction advisory locks, sorted and deduplicated so
  transactions locking the same set never deadlock.
- data/adapter/sql: `DescribeTable`, `ReferencingTables`, `ExportRows`, `ImportRows` and `DeleteScope` export and
  import the rows of a table for one scope column (per-tenant backup, restore and wipe) without raw SQL. Postgres.
- pkg: `App.PrometheusWithToken` (metrics behind a bearer token, 404 otherwise), `RunHealthProbe` (the binary is its
  own Docker HEALTHCHECK), `FormatMetrics` (Prometheus text for custom gauges), `BearerTokenValid` and `Sealer`
  (AES-256-GCM for secrets at rest, key derived by HKDF from a master secret and a purpose).
- pkg: build tag `nitro_noamqp` drops the RabbitMQ client, like `nitro_nonats` and `nitro_nokafka`.
- data/adapter/sql: `NewQueue` is a durable `queue.Queue` on Postgres (no broker): `FOR UPDATE SKIP LOCKED` across
  replicas, lease, exponential backoff, dead letters, and `Publish` inside the business transaction.
- storage (new modules): `storage.Store` for object storage, with `storage.NewDisk` (a directory per bucket, atomic
  writes, HMAC-signed links served by `Disk.Resolve` + `Ctx.SendFile`; no extra process) and `storage/s3` for
  S3-compatible services (AWS, R2, B2, MinIO).
- storage: `SingleBucket` maps logical buckets to prefixes of one physical bucket; `storage/s3` presigns against
  `Config.PublicEndpoint` (internal endpoint for calls, public host for links).
- fasthttp: `App.Test` returns streamed bodies (`SendFile`, `SetBodyStream`); they came back empty.
- metrics: `nitro_requests_server_errors` counts 5xx only (`nitro_requests_errors` also counts 4xx), so a 5xx alert
  needs no proxy metrics.
- identity: `VerifyCredentials` checks an e-mail and password without starting a session, under the login limiter,
  for app flows where an existing account proves it is the one being linked.
- identity: `EndTenantSessions` ends the sessions of a tenant, or of one account in it, through the optional
  `TenantSessionStore` (memory and sqlstore; sqlstore migration 00011 indexes sessions by tenant).
- identity: `CreateAccount` (an account created by the app, optionally with the e-mail already verified; reports
  `ErrEmailTaken`) and `CreateOrgFor` (an organization owned by a given account, without a session; `OrgInput.ID`
  presets its id). Both join a surrounding transaction of the same database, for provisioning flows.
- data/gateway: `TxScope` (`WithTxScope`) applies per-request settings at the start of every transaction; statements
  outside `InTx` run in a short implicit transaction when the context has settings, and the SELECT cache key includes
  them, so a cached result never crosses scopes.
- data/adapter/pgx: `WithSetLocal` / `SetLocalScope` bind Postgres settings with `set_config(…, true)` through
  `TxScope`, for row level security per tenant; safe with PgBouncer in transaction mode.
- domain, pkg: `TenantFrom` / `WithTenant` carry the request tenant in a `context.Context`; `TenantMiddleware` and the
  identity middleware now put the session's tenant in the request context.
- data/adapter/sql: `WithSetLocal` (Postgres), the same as `pgx.WithSetLocal` for apps opened with `sqladapter.OpenEnv`.
- identity: `WithoutOrgCreation()` keeps organizations on without mounting `POST {prefix}/orgs`, for apps that create
  organizations only through their own flow (`CreateOrg` / `CreateOrgWith`).

### Fixed

- domain: `JSON[T]` and `JSONSlice[T]` (`nitro.JSON`, `nitro.StringSlice`) return the JSON text as a `string` from
  `Value()`, not `[]byte`. With pgx in simple protocol mode (`pgbouncer=true`) a `[]byte` parameter is sent as a bytea
  literal and Postgres rejected the insert with `invalid input syntax for type json`.
- data/adapter/pgx: uuid columns come back as canonical text in row maps (`Gateway.Query`, `Store.Find`, Resource
  responses), not as `[16]byte`, which scanned into a `string` field became `"[1 162 …]"` and encoded to JSON as an
  array of numbers.
- blinq/query: `OnConflict`, `DoNothing` and `DoUpdate` on an `InsertInto` turn it into an upsert, as `UpsertInto`. The
  INSERT compiler has no conflict clause, so it was dropped silently and the statement failed on the first duplicate.

## [2.4.6] - 2026-12-11

### Added

- notify/mail: `Email.From` sends one message from another address (a tenant's own, also the envelope sender) and
  `Email.DKIM` signs it (RFC 6376, relaxed/relaxed; rsa-sha256 or ed25519-sha256). `DKIMRecord` gives the TXT record
  that publishes the key.
- notify: `WithMailFrom` picks each e-mail's sender and DKIM key, such as by tenant; a failed lookup is retried like a
  failed delivery.

## [2.4.5] - 2026-12-11

### Added

- webhooks/safehttp: `Dialer` (the address check for protocols other than HTTP, such as a database to import from)
  and `Resolve` (one address to pin, refusing a host when any of its addresses is not allowed).

## [2.4.4] - 2026-12-11

### Added

- identity: `EndSessions` revokes every session of an account as an administrator (an operator demoted, an account
  suspected to be compromised): tokens already issued stop working at once, also where a role is read from them,
  and the account can sign in again.

### Security

- `golang.org/x/net` 0.64.0 (GO-2026-7051, CPU in IDNA processing) and `github.com/beevik/etree` 1.7.1
  (GO-2026-6817, quadratic `Element.Text`, reached by SAML responses) in every module that requires them.

## [2.4.3] - 2026-12-11

### Added

- identity: `WithMailBrand` brands the e-mails sent on behalf of an organization (invitations): the app's name and
  the base of the link come from the organization (a reseller's own console domain); `Message.OrgID` tells the mailer
  which organization a message is for.

## [2.4.2] - 2026-12-11

### Added

- identity: `ImportTOTP` turns TOTP on with a secret the account already has, for migrations and provisioning.
- billing: `SetPlans` replaces the catalog at run time (plans kept in the app's database), validated and synced
  before it takes effect.
- webhooks: `MessageFilter.EndpointID` (and `GET /messages?endpoint_id=`) lists the messages sent to one endpoint,
  for a per-endpoint delivery log.
- billing: `Collect` charges an open invoice now with the saved payment method ("pay now"), one attempt a minute
  per invoice.

## [2.4.1] - 2026-12-10

### Added

- **identity:** `Config.APIKeyPrefix` (`IDENTITY_API_KEY_PREFIX`) sets the prefix of the API keys an instance issues
  (default `nk_`), and `Config.LegacyAPIKey` accepts keys of another shape imported from a previous system, as long as
  their stored hash is the SHA-256 of the whole key.
- **identity:** `Hooks.OnEventTx` receives every event inside the change's transaction, for a transactional outbox;
  `OnEvent` still runs after commit.

## [2.4.0] - 2026-12-10

Identity, billing, notify and webhooks release. Moving from `nitro.AuthRoutes`: see "Migrating from `AuthRoutes`" in
`docs/guide/identity.md` (bcrypt hashes are kept and re-hashed at the next sign-in).

### Added

- **`identity/audit`: audit log**, ported from Berth. A post-middleware records every authenticated change
  (method, normalized path with `{org}`/`{id}`, status, actor: account, API key or OAuth client), other services
  send theirs through a batching `Client` to `MountIngest` (recorded as themselves), identity events join through
  `FromEvent`; organizations' administrators (`MountOrg`) and the platform (`MountAdmin`) read and export it
  (JSON, CSV with formula escaping, NDJSON) with filters. `Store` with `MemoryStore`, `audittest.StoreSuite` and
  `sqlstore.Store.Audit()` (migration `00010`).
- **identity: account data export** (`ExportAccount`, `GET {prefix}/me/export`, sudo): the account, memberships,
  sessions, passkeys, linked identities and activity as JSON, never a secret; `Hooks.OnExportAccount` adds the
  app's data (LGPD art. 18 / GDPR art. 15).
- **`identity/sso` and the module `identity/saml`: enterprise single sign-on**, ported from Berth. Per-organization
  SAML 2.0 identity providers, e-mail domains proved by DNS TXT records (one organization per verified domain),
  just-in-time accounts joining with a default role, optional enforcement (`SSO_REQUIRED` for other sign-in
  methods; global-role accounts exempt), discovery by e-mail, metadata, replay protection, IdP-initiated answers
  restarted through the browser's state. `Store` with `MemoryStore`, `ssotest.StoreSuite` and
  `sqlstore.Store.SSO()` (migration `00009`). identity: `StartFederated`, `FinishFederated`, `FailFederated`,
  `SetFederatedCookie`, `SetSessionCookie`, `AddSignInCheck`, `ErrSSORequired`, `AMRSSO`, `JoinOrg`.
- **`identity/scim`: SCIM 2.0 provisioning of organization members**, ported from Berth. The identity
  provider's users become invitations and memberships, its groups map to roles (most privileged wins), deactivated
  or deleted users leave, owners are never touched. Administrators' endpoints (`/auth/orgs/:org/scim`, token shown
  once) and the provider's API (`/Users`, `/Groups`, discovery endpoints; filters, paging, PATCH dialects of Entra
  ID and Okta; throttled bad tokens). `Store` with `MemoryStore`, `scimtest.StoreSuite` and
  `sqlstore.Store.Scim()` (migration `00008`). identity: `ProvisionMember`, `DeprovisionMember`, `OrgAccess`,
  `MayGrant`, `OwnerRole`.
- **`identity/oauthserver`: OAuth 2.1 authorization server and device sign-in**, ported from Berth. Public clients
  registered dynamically (RFC 7591, throttled), authorization code with PKCE S256 only, consent through the app's
  page (`GET`/`POST /oauth/consent` with the person's organizations and grantable scopes), token endpoint for codes,
  refresh tokens and device codes, revocation (RFC 7009), metadata (RFC 8414), device authorization (RFC 8628) for
  first-party clients (the person's own session) and third-party ones (delegated to an organization), the person's
  grants (`GET`/`DELETE /oauth/grants`). Grants are delegated identity sessions. `Store` with `MemoryStore`,
  `oauthservertest.StoreSuite` and `sqlstore.Store.OAuth()` (migration `00007`). identity:
  `RefreshClient`, `RevokeToken`, `Limiter`, `LimitIP`, `Now`, `OrganizationsEnabled`; the plain `Refresh`
  refuses delegated sessions.
- **identity: organization slugs, deletion and restore.** `Organization.Slug` (unique; derived from the name with
  a random suffix when taken, or chosen), `CreateOrgWith`, `UpdateOrg`, `OrgBySlug`, `LookupOrg`, `Slugify`,
  `ValidSlug`; `DeleteOrg` (orgs.manage + sudo: members' roles removed at once, API keys and invitations stop
  working), `DeletedOrgs`/`RestoreOrg` for former owners within `IDENTITY_ORG_RESTORE_WINDOW` (7 days) and
  `PurgeDeletedOrgs`. Routes `GET /orgs/deleted`, `DELETE /orgs/:org`, `POST /orgs/:org/restore`, `PATCH /orgs/:org
  {slug}`; events `org_deleted`, `org_restored`, `org_purged`; Store methods `OrgBySlug`, `DeletedOrgs`, `PurgeOrg`
  (`ErrDuplicateSlug`); `sqlstore` migration `00006` (`removed_*` columns: a `deleted_at` column would make BLinq
  hide the rows).
- **identity: delegated sessions and `IssueSession`** for extensions (OAuth server, device authorization,
  SSO): `identity.WithScopes(map[string]identity.Scope{…})` declares what an account may delegate to an OAuth
  client (each scope gives a role in the tenant and needs a permission there); `(*Identity).IssueSession` starts a
  cookie or token session for an account an extension authenticated, optionally delegated (`ClientID`, `Scopes`,
  `TenantID`); `GrantableScopes`, `NormalizeScopes`, `RevokeSessionByID`; `Principal.ClientID`/`Scopes` and the
  `client_id`/`scope` access-token claims (RFC 9068). A delegated session acts only with its scopes' roles, keeps
  them only while the account still holds the required permission in the tenant (global roles never count), cannot
  switch tenants or manage the organization. Event `session_issued`; `sqlstore` migration `00005`
  (`auth_sessions.client_id`, `scopes`).
- **Microsoft and Apple sign-in:** `nitro.MicrosoftOAuth` (Entra ID and personal accounts; the user comes
  from the ID token, verified against the JWKS; e-mail verified only for personal accounts or with
  `xms_edov`) and `nitro.AppleOAuth` (ES256 client secret, `form_post` callback served by identity on
  `POST /auth/oauth/:provider/callback` with a `SameSite=None; Secure` state cookie).
- **Native app redirects:** `identity.Config.NativeRedirects` (`IDENTITY_NATIVE_REDIRECTS`) lets token-mode
  OAuth land on a reverse-DNS scheme or the loopback (RFC 8252).
- `identity.Argon2id.Concurrency` caps the hashes computed at once (default `GOMAXPROCS`).
- **`billing` module** (`github.com/rodrigocelsius/go-nitro/billing/v2`): plans with features and
  limits, monthly and yearly subscriptions, metered usage, coupons, credits, invoices, dunning and payment
  providers, ported from pgharbor as a library. Decisions in `billing/ADR.md`; contracts (`Config`/`BILLING_*`
  with the owner, currency, invoice prefix, due and retry days; `Store`; `Provider` with the raw
  `WebhookRequest`; `Event`/`Hooks.OnEvent`); money as `int64` minor units in `billing/domain`.
  Service: the plan catalog (`Define`/`Plan`), customers per owner, `Subscribe`/`ChangePlan` (with `Preview`)/
  `Cancel`/`Resume`, idempotent `RecordUsage`, charges and `InvoiceNow`, the leased `RunRound` (periods,
  numbered invoices, claimed collection, dunning, spend limit, trial notices), verified webhooks, admin
  actions with audit events, the outbox delivered to `Hooks.OnEvent`, `MemoryStore` and `billingtest`.
  Providers over `net/http`: `billing/manual` (signed `X-Billing-Signature` webhooks; `+pay`/`+fail` in
  development) and `billing/stripe` (Checkout setup, off-session PaymentIntents keyed per invoice × attempt,
  Customer Portal, refunds, `Stripe-Signature` with tolerance); `MountWebhooks` serves
  `POST /billing/webhooks/:provider`.
  HTTP: `Mount` (owner routes: summary, plans, subscribe/change with `?preview=true`, cancel, resume, coupon,
  payment method, invoices with an HTML view, pay link, usage) and `MountAdmin` (`billing.admin`; money
  actions behind `Sudo` and audited); entitlements `Of`, `RequireActive`, `Require`, `Within`; OpenTelemetry
  metrics and spans. `billing/sqlstore` (new module): Postgres/SQLite store with embedded migrations
  (`bil_*`).
  Brazilian providers: `billing/asaas` (PIX, boleto and card with the saved card afterwards; token-checked
  webhooks confirmed through the API) and `billing/mercadopago` (Checkout Pro; `x-signature` webhooks
  confirmed through the API). Panel setup in `billing/PROVIDERS.md`.
  `nitrogen install billing [--provider manual|stripe|asaas|mercadopago]`: env, config, `internal/billing`
  (catalog, setup with the SQL store, `Mount`/`MountAdmin` behind identity with sudo, the round), invoice and
  trial e-mails through notify and `invoice.*`/`subscription.*` through webhooks when installed; `nitrogen
  routes`/`openapi` list billing's routes. `billing.MaxAmount` (10^13 minor units) caps charges, credits,
  spend limits and coupons; Stripe webhooks without an amount or PaymentIntent id are refused. Example
  `examples/v1/billing`; guides `docs/guide/billing.md` (en/pt).
- **identity:** `(*Identity).RequireSudo()` middleware for other modules' sensitive routes (403
  `REAUTH_REQUIRED` outside the sudo window).
- **`notify` module** (`github.com/rodrigocelsius/go-nitro/notify/v2`, new): notifications by e-mail,
  in-app feed, chat, SMS and push with preferences, durable retries, idempotency, delays and digests. Decisions
  in `notify/ADR.md`; contracts (`Config`/`NOTIFY_*`, `Channel`, `Permanent`, `Recipient`/`Resolver`, `Store`,
  `Hooks`).
  Core: `notify.Define(templatesFS, notify.Type("invoice.paid", notify.Category(…), notify.Channels(notify.Mail,
  notify.InApp), notify.Required(), notify.Digest(d), notify.Sample(v)))` validated at boot (missing or broken
  templates, fields absent from the sample, in every locale); per-channel templates with locale fallback
  (`pt-BR` → `pt` → root), `html/template` for HTML, `money`/`date`/`url` and `.Link`; `n.Send(ctx, type,
  notify.To(ids...), data, notify.Key/SendAt/Tenant/Locale/Via)` inside the app's transaction (in-app written at
  once, idempotent per tenant × recipient × type); `n.Start(ctx)`/`n.Flush(ctx)` deliver with leases, the retry
  schedule with jitter and `Permanent` errors; preferences, required types, per-recipient rate limit, digests and
  signed one-click unsubscribe links. `notify/mail`: SMTP (STARTTLS/implicit TLS, ported from identity),
  multipart text + HTML, stable `Message-ID`, `List-Unsubscribe`/`List-Unsubscribe-Post` (RFC 8058), header
  injection refused (fuzzed), `LogSender`. `MemoryStore` (joins the app's transaction) and `notifytest` (Kit,
  clock, recording channel/mailer/events, fake SMTP server).
  Persistence and feed: `notify/sqlstore` (BLinq on Postgres/SQLite, `ntf_*` tables with a prefix, embedded goose
  migrations, `Migrate`) and `notifytest.StoreSuite`; `n.Mount(app, "/notifications", notify.RecipientOf(…))`
  serves the recipient's feed (cursor pages, unread count, read, read-all, archive), `GET /stream` (server-sent
  `notification`/`unread_count`, heartbeat, streams per user capped, `n.CloseStreams()` before shutdown),
  preferences per category × channel (Required ones locked) and public one-click unsubscribe (`GET` asks, `POST`
  acts, RFC 8058; versioned HMAC token); `notify.WithRelay` and `notify/redisrelay` share feed events across
  replicas over Redis pub/sub; metrics `notify.sent`, `notify.deliveries{channel,result}`,
  `notify.queue.delay_ms`, `notify.deliver.latency_ms`, gauges `notify.deliveries.pending` and `notify.streams`.
  Chat and administration: the `chat` channel posts to the tenant's Slack, Discord, Microsoft Teams (Adaptive
  Card) and Google Chat incoming webhooks through `webhooks/safehttp`, once per `Send` and tenant, filtered by
  category; URLs validated per service, sealed at rest and shown masked. With `notify.TenantOf` and
  `notify.AuthorizeWith` (`notifications.manage`), `Mount` adds `/chat-targets`, `/deliveries` (filters, cursor)
  and `/deliveries/:id/resend`.
  More channels: push devices (`ntf_devices`, sealed tokens, `GET/POST /devices`, `DELETE /devices/:id`,
  `/devices/config`) and `notify.WithPush`; submodules `notify/fcm` (FCM HTTP v1, service account JWT signed
  locally), `notify/webpush` (RFC 8030/8291/8292 with VAPID, checked against the RFC 8291 vector),
  `notify/twilio` (SMS) and `notify/whatsapp` (Cloud API templates), with no third-party dependencies.
  CLI and docs: `nitrogen install notify` (types, embedded templates, setup with `notify/sqlstore` when the app
  has a database, `/notifications` mounted and identity's e-mails routed through notify when identity is
  installed) and `nitrogen make:notification <type> --mail --inapp …`; `nitrogen routes`/`openapi` expand
  notify's `Mount`; `notify.Config.MailSender()` (`SMTP_URL`/`SMTP_FROM`); example `examples/v1/notify`; guides
  `docs/guide/notify.md` (en/pt). Security tests: escaping, CRLF, forged unsubscribe tokens, SSRF, send limits,
  fuzzed templates and tokens.
- **`webhooks` module** (`github.com/rodrigocelsius/go-nitro/webhooks/v2`, new): outbound webhooks in
  the Standard Webhooks format with retries, history and tenant management, and inbound verification. Decisions
  in `webhooks/ADR.md`; contracts (`Config`/`WEBHOOKS_*`, `Define`/`Event` catalog, `Store`, `Hooks`).
  Core: `wh.Publish(ctx, tenant, type, payload, webhooks.Key(k))` (idempotent per tenant, fan-out to the
  subscribed endpoints, joins the app's transaction), `wh.Start(ctx)` / `wh.Flush(ctx)` deliver with leases,
  HMAC `v1` signatures, the Svix schedule with jitter, `Retry-After`, 410 → disabled, 3xx = failure, timeouts and
  a per-endpoint circuit breaker; endpoints with sealed `whsec_` secrets; `webhooks/signature` (Standard Webhooks
  sign/verify, spec vectors, fuzzed), `webhooks/safehttp` (anti-SSRF client: resolved-address check at dial,
  every special-purpose IPv4/IPv6 range, no redirects, no environment proxy; `ValidateURL`), `MemoryStore` and
  `webhookstest` (programmable receiver, fake clock, Kit).
  Production: `webhooks/sqlstore` (BLinq on Postgres/SQLite, `wh_*` tables with a prefix, embedded goose
  migrations, `Migrate`, leases by conditional UPDATE across replicas, outbox inside `db.InTx`),
  `webhookstest.StoreSuite`, secret rotation with dual signatures for 24 h, endpoints disabled after
  `DisableAfter` of failures (`endpoint.disabled`), `message.failed`, retention (`Maintain`), OTEL span per
  attempt and metrics (`webhooks.attempts{result}`, latency, queue delay, pending, published).
  Management API: `wh.Mount(app, prefix)` (event types, endpoints CRUD, rotate-secret, enable/disable, test,
  recover, messages with cursor paging, attempts, resend; tenant from the `authz.Subject` or `TenantOf`,
  `webhooks.read`/`webhooks.manage` or `AuthorizeWith`; secrets only on create/rotate with `no-store`) and the
  same operations in Go (`Messages`, `Message`, `Attempts`, `Resend`, `Recover`, `SendTest`). Inbound:
  `VerifyStandard(secret, Tolerance, AlsoSecrets, RememberIn, MaxBody)` and `VerifyHMAC(header, prefix,
  secret, ReplayHeader)` middlewares; a replayed id answers 409 `WEBHOOK_REPLAYED`.
  `Mount` requires `TenantOf` and `AuthorizeWith` (panics without them): the module does not import identity;
  `nitrogen install webhooks` generates both from `identity/authz`. Ed25519 (`v1a`): `WEBHOOKS_SIGNING_KEY`,
  `wh.PublicKey()`, `signature.NewSigningKey`/`SignEd25519`/`VerifyEd25519`, `VerifyStandardKey`.
  `webhookstest.Serve`/`NewClient` for HTTP tests. CLI: `nitrogen install webhooks` (env, config,
  `internal/webhooks`, SQL store when a database is installed, management API and permissions with identity);
  `nitrogen routes`/`openapi` expand `wh.Mount`. Example `examples/v1/webhooks`; guides
  `docs/guide/webhooks.md` (en/pt) with the OWASP checklist.
- **`identity` module** (`github.com/rodrigocelsius/go-nitro/identity/v2`): complete, headless
  account management mounted with `id.Mount(app, "/auth")`. Register (uniform 202, no account
  enumeration), e-mail verification and resend, login (dummy hash, per-IP and per-account
  throttling with `Retry-After`, argon2id with bcrypt re-hash), logout and logout-all, rotating
  refresh tokens with reuse detection, `GET/PATCH/DELETE /me`, forgot/reset/change password,
  e-mail change with confirmation, a 10-minute sudo window (`/confirm-password`), and per-device
  sessions (`GET /sessions`, `DELETE /sessions/:id`). Browsers get a `__Host-` cookie with
  `Sec-Fetch-Site`/`Origin` cross-origin protection; API clients get EdDSA access JWTs
  (`/.well-known/jwks.json`) checked against the live session. `id.Middleware()` fills the same
  request values as `nitro.JWTMiddleware`, so `c.Claims()`, `c.UserID()` and `RequireRole` work
  unchanged; `identity.NewVerifier` lets other services verify tokens with `nitro.JWTMiddleware`.
  Memory store, limiter and log mailer for development; `identitytest` for tests.
  Production adapters: `identity/sqlstore` (BLinq on Postgres or SQLite, embedded goose
  migrations with a table prefix, `sqlstore.Migrate`), `identity/redislimiter` (shared
  fixed-window limits on Redis/Valkey, memory fallback when Redis is down) and `SMTPMailer`
  (`SMTP_URL`, STARTTLS or implicit TLS). Audit trail with `GET /me/activity` (`IDENTITY_AUDIT`),
  `identity.ConfigFromEnv`, OTEL spans per flow, and `identitytest.StoreSuite` to check any Store.
- **`identity/authz`**: permissions declared once (`authz.Define`, `authz.Roles` with `res.*` and `*`
  wildcards, validated at boot), route checks (`authz.Can`, `CanAny`, `CanAll`, `RequireMFA`),
  `authz.ResourceGuard` for Resources (CRUD and Commands), per-record policies (`authz.Policy`,
  `authz.Authorize`, `AuthorizeContext` in Resource hooks), bypass roles and a pluggable `Engine`. It reads
  `c.Claims()`, so it works with `nitro.JWTMiddleware` too. With `identity.WithAuthorizer`: roles per tenant,
  `POST /auth/tenant` to switch the active tenant, role changes applied to live tokens (`azv`), roles that
  need a second factor, effective permissions in `GET /auth/me`, and `id.MountAdmin` (tenant-scoped role
  administration without privilege escalation). Guide: `docs/guide/authorization.md`.
- **`identity` MFA**: TOTP (RFC 6238, `identity/otp`) with single-use codes across replicas, secrets
  sealed with AES-256-GCM, and 10 recovery codes. Login answers `401 MFA_REQUIRED` with a challenge,
  finished with `POST /auth/login/mfa`; `GET /auth/mfa`, `POST /auth/mfa/totp` (+ `/confirm`),
  `DELETE /auth/mfa/totp` and `POST /auth/mfa/recovery-codes` manage it (sudo and a code where it
  matters), with alerts by e-mail and other sessions signed out. Wrong codes are throttled per account.
  `Config.MFARequiredRoles` and `authz.MFARoles` keep roles out of sessions without a second factor.
  `identitytest.TOTPCode` for tests.
- **`identity/authz/casbinauthz`** (new submodule): an `authz.Engine` over a Casbin enforcer — `DefaultModel`
  (RBAC with domains = tenants), `NewEnforcer`, `Validate` against the permission catalog, `WithRequest` for other
  models. Asks per role and per subject id; bypass roles and API-key subjects keep their behavior.
- **`identity` organizations and API keys**: `identity.WithOrganizations("owner")` (with `WithAuthorizer` and
  `identity.OrgResources()`) mounts `/orgs*` and `/invitations/*`: organizations are tenants, members are role
  assignments, invitations by e-mail are single use (accept signed in, or register verified), nobody grants more
  than they hold and the last owner stays. API keys (`nk_…`, hashed, scoped to declared permissions, expiring,
  revocable) are accepted by `Middleware()` with an `authz` subject of exactly their permissions
  (`authz.PermissionSubject`, `authz.Set`); account routes refuse them. Migration `00004_orgs.sql`.
- **`identity` passkeys**: `identity.WithPasskeys(passkey.MustNew(passkey.FromIdentity(cfg)))` (submodule
  `identity/passkey`, go-webauthn) mounts `POST /login/passkey/begin` + `/finish` (discoverable credentials, no
  e-mail asked, user verification required, `amr` `hwk` counting as two factors) and `GET/POST/DELETE /passkeys`
  (sudo, e-mail alert, 20 per account, the last sign-in method kept). Ceremonies are stored server side and used
  once; a signature counter that goes backwards refuses the sign-in. New Store methods for `Passkey` and
  `Challenge` and migration `00003_passkeys.sql`.
- **`identity` social sign-in**: `identity.WithOAuth(nitro.GoogleOAuth(…), …)` mounts `/oauth/:provider`,
  its callback, `/oauth/exchange`, `/oauth/:provider/link` and `/identities` (state + PKCE in a sealed HttpOnly
  cookie, cookie or token mode, links only by provider-verified e-mail, MFA kept, redirects only to the app or
  trusted origins). New Store methods for `ExternalIdentity` and migration `00002_identities.sql`.
- **`identity` sign-in by e-mail**: `IDENTITY_EMAIL_LOGIN=true` mounts `POST /login/email` and
  `/login/email/verify` (magic link or 6-digit code for the same challenge, single use, 5 code attempts,
  `amr` `email`, MFA still required when on; redeeming it for an unverified account drops the unproven password).
- **`identity` breached passwords**: `identity.HIBP()` (Have I Been Pwned range API with k-anonymity and
  padding; fail open by default, `HIBPFailClosed()` to refuse while it is down) and `IDENTITY_HIBP=true`.
- **`nitrogen install identity`**: env (`IDENTITY_SECRET` only in `.env`), `Identity identity.Config`
  in the config, `internal/auth/identity.go` (SQL store migrated at boot after `install postgresql|sqlite`,
  memory otherwise) and `internal/auth/roles.go`, wired before the routes with every Resource behind a
  session. `nitrogen routes` and `nitrogen openapi` list the routes of `id.Mount` and `id.MountAdmin`.
  Example `examples/v1/identity`; guides `docs/guide/identity.md` (with an OWASP ASVS checklist) and
  `authorization.md`, in English and Portuguese.
- `domain/money`: exact arithmetic — `Add`, `Sub`, `Times`, `Ratio` (pro-rata,
  half away from zero, big-int exact), `Neg`, `IsNegative`, `Cmp`, `Sum`,
  `Allocate` (splits without losing a cent); `ErrCurrencyMismatch`,
  `ErrOverflow`. `nitro.SumMoney` re-exports `Sum`.
- `pgx.Store.DeleteWhere(ctx, filter)`: deletes every row matching a BLinq filter and
  returns rows affected (the DELETE counterpart of `UpdateWhere`). A filter without
  WHERE is refused with `ErrUnfilteredDelete`, so a missing predicate never empties a table.
- `pgx.Store.Insert(ctx, rows...)`: INSERT without RETURNING for write-only tables
  (outbox, audit trail) whose row level security grants INSERT but not SELECT to the
  writer; fills ids and timestamps like `CreateOne`.
- `App.Handle(method, path, handler, mws...)` and `Group.Handle(...)`: register a route
  whose method is known only at run time (route tables). An unsupported method is
  recorded as a configuration error (`app.Err()`, refused at `Listen`).

### Fixed

- **SSE streamed through the default middlewares**: the access log, `ETagMiddleware` and `CompressMiddleware`
  called fasthttp's `Response.Body()`, which drains a body stream to its end, so a `nitro.SSECreate` route on an
  app with the defaults sent nothing until its handler returned. They now skip streamed responses.
- **`notify/mail.ParseURL` no longer leaks the SMTP password**: a malformed `SMTP_URL` returned `url.Parse`'s
  error, which quotes the whole URL; only the cause is kept now.
- **Resource commands and queries see the request.** Their handlers got a context without the HTTP request,
  so `nitro.RequestFrom`, `authz.AuthorizeContext` and `authz.FromContext` failed there while they worked in
  the CRUD hooks. They now carry it like the hooks.
- **`identity`: `POST /auth/login/mfa` enforces the same-origin rule of cookie sign-ins**, so a cross-site page
  cannot finish an MFA sign-in in the victim's browser (login CSRF).
- **Validation of embedded structs.** Fields promoted from an embedded struct without a JSON name were reported under the struct's name (`embedded_base.name` instead of `name`, the key the client sent), and the `validate` tags of an *unexported* embedded struct were never checked although `encoding/json` decodes its fields. Both now follow `encoding/json`: promoted fields use the parent's path and are validated; an embedded struct with a JSON name (`json:"base"`) keeps its prefix.

### Security

- Unsubscribe tokens, MFA challenges and sealed values refuse CR/LF, which base64 decoding skips (found by
  `FuzzUnsubscribeToken`).
- Password hashing is bounded in memory under load (`Argon2id.Concurrency`).

- **Review and report:** [`docs/security/2026-12-modules.md`](docs/security/2026-12-modules.md) (scope,
  method, findings F1–F12, tools, accepted risks); `SECURITY.md` lists the modules and asks for Go ≥ 1.26.11
  (GO-2026-6859 in `net/http`). Fixes:
  - **identity:** the last-owner check and the change run in one transaction holding the organization: two
    owners removing each other at once no longer leave it without one.
  - **notify:** the sealed data of `Sensitive()` types takes `notification:` + its id as associated data.
- **Fuzz, races and tools:** races with 16 goroutines on Postgres for refresh rotation, one-time codes and
  links, coupons, payment notifications, rounds and deliveries; `asaas: FuzzWebhook`; CI jobs `security`
  (gosec, 1 min of fuzzing per target) and `secrets` (gitleaks), and a nightly workflow (30 min per fuzz target,
  races 50 times on Postgres). Fixes:
  - **notify:** the per-recipient rate limit is atomic across workers and replicas (`Store.TakeSendSlot`/
    `ReleaseSendSlot` replace `CountSent`; table `ntf_rate_slots`, migration `00003`).
  - **billing:** one owner's changes run one at a time (`Store.LockOwner`): a coupon raced from many requests is
    redeemed once. asaas and Mercado Pago refuse a payment with no value.
  - **notify:** the `money` template helper refuses amounts outside int64.
- **Attack suites** over the new `examples/v1/saas` (identity with organizations, notify, webhooks and
  billing, generated by the CLI), on SQLite and Postgres: authorization matrix over every route × role ×
  tenant × anonymous × API key, sudo, SSRF, forged payment notifications and unsubscribe tokens, XSS, CRLF,
  mass assignment, malformed bodies, limits, slow/huge receivers and cross-module integrations. Fixes:
  - **identity:** assigning a role (admin and organization routes) and inviting need sudo.
  - **identity:** `(*Identity).SessionCheck(c)` re-validates the caller's session or API key later on.
  - **notify:** `StreamCheck(fn)` ends a feed stream at the next heartbeat once its session ends (logout,
    revocation, account disabled); `nitrogen install notify` wires it to identity (`notify.Sessions`).
  - **notify:** `Sensitive()` types keep their data sealed at rest with `NOTIFY_SECRET`; identity's
    generated `auth.message` (verification and reset links) is one.
  - **webhooks/safehttp:** `ValidateURL` refuses IPv4 in non-canonical forms (`127.1`, `0x7f.0.0.1`);
    blocked attempts (webhooks and notify) no longer record the resolved address.
  - **billing:** without `BILLING_APP_URL` payment-method return URLs are refused outside development
    (open redirect); a customer's e-mail is one plain address.

## [2.3.0] - 2026-11-12

### Added
- **Asymmetric JWT with key rotation.** `nitro.JWTProviderWithKeys(cfg, nitro.JWTKeys{Signing: …})` signs with RSA (RS256, ≥ 2048 bits), ECDSA P-256 (ES256) or Ed25519 (EdDSA) instead of the shared HS256 secret; tokens carry `kid`. `RotateSigningKey` switches keys while the old one keeps validating, `RetireKey` drops it, and `app.JWKSRoute("/.well-known/jwks.json", provider)` publishes the public keys. A token with an unknown `kid`, or an algorithm other than the one registered for its key, is rejected.
- **Per-account login limit.** `/login` of `AuthRoutes` / `KeycloakAuthRoutes` answers 429 (`TOO_MANY_ATTEMPTS`, with `Retry-After`) after 10 failed attempts for one account in 15 minutes, whatever the client IP; a successful login clears the count. `auth.WithAccountRateLimit(max, window)` tunes or disables it.
- **Cursor (keyset) paging** — `ResourceConfig.CursorPaging`: list responses carry `next_cursor`, and `?cursor=<token>` (or `?cursor=start`) continues with a seek on `(sort columns, primary key)` instead of `OFFSET` + `COUNT(*)`. BLinq stores and `MemoryRepo`; `domain.ListQuery.Keyset` / `After` for custom repositories.
- **Strict list queries** — `ResourceConfig.StrictQuery`: an unknown query parameter answers 400 `UNKNOWN_QUERY_PARAM` and a `?sort` outside `Sortable` answers 400 `INVALID_SORT`, instead of being ignored (`AllowQuery` lists tolerated extras).
- **HTTP/2** — `app.ListenHTTP2(addr, certFile, keyFile)` serves the app over HTTP/2 and HTTP/1.1 through Go's `net/http` (TLS with ALPN, or cleartext h2c with empty cert/key); `app.NetHTTPHandler()` exposes the same bridge as an `http.Handler`. Request bodies are buffered and WebSocket upgrades are unavailable on the bridge.
- **`c.StreamBody(fn)`** streams the response to the connection while `fn` produces it (chunked, `w.Flush()` sends); `c.Stream` keeps building the body in memory.
- `c.VisitQuery(fn)` on `domain.Ctx` enumerates the query string.
- In production, `AuthRoutes` warns when JWT revocations are kept in memory (`provider.UsesMemoryRevocation()`).
- `nitro.ErrAbort` / `c.Abort()`: a pre-middleware that already wrote its response stops the pipeline without the framework touching status or body.
- `c.OnDone(fn)`: cleanup that runs when the request finishes (also on panic) — pre-middlewares cannot wrap the handler.
- `Config.Server` (`nitro.ServerConfig`): `ReadTimeout`, `WriteTimeout`, `IdleTimeout`, `ReadBufferSize`, `WriteBufferSize`, `Concurrency`, `MaxConnsPerIP`, `StreamRequestBody`. These were hard-coded.
- `Retry-After` on 429 responses of `RateLimit` / `SlidingWindowRateLimitMiddleware`.
- CI: `staticcheck` on every module; concurrent router lookup test under `-race`.

### Fixed
- **`TimeoutMiddleware` / `app.Timeout(d)` cancelled the request context before the handler ran** (`defer cancel()` in a pre-middleware), so every Store call failed with `context canceled`. The deadline now lives until the request finishes.
- **Router:** `/users/:id` and `/users/:name/posts` could not coexist (`/users/1` answered 404) — parameter names now belong to the route, not to the tree edge. Lookup backtracks, so `/items/me` + `/items/:id/detail` resolves `/items/me/detail`. A parameter no longer matches an empty segment (`/users/` is not `/users/:id` with `id=""`).
- **Data race in the router:** every dynamic lookup incremented an unsynchronized hit counter that nothing read. The counter and the unused `SortChildrenByHits` / `FlattenTree` are gone; the tree is immutable after registration.
- Requests with more than 4 KiB of headers (identity-provider JWTs, several cookies) were rejected with 431: the read buffer default is now 16 KiB.
- Resource lists over SQL had no `ORDER BY` unless the client sorted, and no tiebreaker when it did, so pages could repeat or skip rows. The primary key is always the last sort key.
- `ShutdownWithContext` leaked a goroutine and left connections open when the context expired; it now delegates to fasthttp's own context-aware shutdown.

- **Timeout no longer discards a completed response.** A handler that finished and wrote its response after the deadline had it replaced by the timeout error, although its side effects had happened (a client retrying the POST would repeat them). The response is now kept; the 503 replaces only a context error, a generic error or no response at all. The post-middlewares also see that 503: the access log and the tracing span used to record a 200/500 the client never received.
- SQLite: concurrent transactions on a file database could fail with "database is locked" under load — SQLite's lock wait is a back-off poll with no fairness, so one writer could lose every round until `busy_timeout` expired. Transactions now queue in order inside the adapter.
- A panic inside a post-middleware ran the earlier post-middlewares a second time (duplicate access-log line and metrics). Only the ones that had not started run after the panic.
- **Linear router** (`Config.UseLinearRouter`): `c.Route()` returned the concrete path (`/users/1`) instead of the template (`/users/:id`), so tracing and metrics labels had unbounded cardinality; a pattern that failed halfway left its captured parameters behind; and `/users/` (what `Group("/users").Get("/")` registers) did not answer `/users` as it does on the default router. In both routers the trailing slash of a registered route is now optional, also for dynamic routes (`/users/:id/` answers `/users/1` and `/users/1/`).

### Changed
- **The per-process Resource cache is now opt-in.** A Resource used to cache `GET /:id` and list pages in memory for 5 minutes unless told otherwise, so with several replicas — or writes made outside the Resource — reads were stale without anyone having asked for a cache. It is now on only with `ResourceConfig.CacheTTL`. The shared read-through on the App cache (`SetCache` / `Config.Cache`) is unchanged. **Behavior change:** set `CacheTTL: 5 * time.Minute` to keep the previous behavior.
- A request that exceeds `Config.RequestTimeout` / `app.Timeout` answers **503** instead of 408 (408 means the *client* was slow to send the request).

### Security
- **The default 1 MiB body limit was not enforced.** `MaxBodySizeMiddleware` wrote the 413 and returned `nil`, so the handler still ran on the oversized body and overwrote the response; the effective limit was fasthttp's 4 MiB. It now returns `PayloadTooLargeError` and the pipeline stops (same for `MaxHeaderSizeMiddleware`, 431). **Behavior change:** bodies between 1 MiB and 4 MiB are now rejected as documented; `Config.MaxRequestBodySize` raises the limit for the whole app (it also drives the default middleware now).
- **Body limit with `Config.Server.StreamRequestBody`.** In streaming mode the server does not enforce `MaxRequestBodySize`, and `MaxBodySizeMiddleware` measured the body by buffering the whole stream: a chunked request (no `Content-Length`) was read into memory in full before the 413. A chunked stream is now capped while it is read — the read fails with `PayloadTooLargeError` at the limit and the connection is closed — and the stream stays available to the handler.
- **Resource list cache key.** The key ignored the filter operator, so `?price_gte=10` and `?price_lt=10` shared one cache entry and answered each other's results. It was also a 64-bit FNV hash over tenant id + client-controlled filter values — forgeable. The key now covers every component (length-prefixed) and is SHA-256.
- **`KeycloakAuthRoutes` had no rate limit.** `/login` and `/refresh` are now limited per client IP like `AuthRoutes` (`DefaultAuthRateLimit` per minute); extra middlewares can be passed.
- **Panics were invisible.** A recovered panic answered 500 but was logged nowhere and skipped the post-middlewares (no access-log line, tracing span never ended). It is now logged through `slog` with method, path, request id and stack, and the post-middlewares run.
- **JWT refresh-token replay.** `RefreshToken` checked and revoked the old JTI in two steps, so concurrent refreshes with one token all minted new pairs. Rotation is now an atomic consume (new optional `jwt.RevocationConsumer`, implemented by the in-memory store and by `redisrevocation` via `SET NX`), and a store error during rotation rejects the refresh instead of being ignored. Reads of the revocation store no longer race with `SetRevocationStore`.
- **`app.CORS()` answered `*` in production.** With no `AllowedOrigins` it ignored the environment, contrary to the documented convention; it now uses `Config.Security.CORS` and is permissive only in development. `nitro.CORSMiddleware()` with no origins still allows any origin (it does not know the environment).
- **CORS `Vary`.** `Compress` overwrote `Vary: Origin`, so a shared cache could serve one origin's `Access-Control-Allow-Origin` to another. Vary tokens are now merged. Denied origins get no `Access-Control-Allow-*` headers at all (an empty `Access-Control-Allow-Origin` used to be sent).
- **Rate limiter under a key flood.** With the per-key table full of live keys (many distinct IPs or API keys), every new key rescanned up to 100k entries under the global lock (~834 µs → ~1.2 µs per request). The full-table sweep now runs at most once per second. `ratelimit.MemoryLimiter` also had no hard cap when every bucket was live; past 131,072 keys new keys share one fail-closed overflow bucket.
- **Resource Queries pagination.** `PageFrom` (the `nitro.Page` passed to `/queries/{name}`) passed `?page` / `?per_page` through unclamped: unbounded pages and negative offsets. It now applies the Resource List caps (`MaxPerPage`, `MaxPage`; defaults 100 / 10,000).
- **Sessions.** `MemorySessionStore` never dropped expired sessions (one leaked entry per login); they are swept every 1024 creates. `RedisSessionStore.Update` used `EXISTS` + `SET`, which could resurrect a session deleted by a concurrent logout; it is now a single `SET XX`.
- **`ListenAutoTLS`.** It skipped `Err()`, so configuration errors (e.g. unprotected Resources in production) did not stop the boot. It also had no certificate cache (every restart re-issued certificates and hit Let's Encrypt rate limits) and did not advertise the `acme-tls/1` ALPN protocol, so the TLS-ALPN-01 challenge could not complete. Certificates are cached in `NITRO_AUTOCERT_DIR` (default `./.autocert`, added to the generated `.gitignore`), ALPN is `http/1.1` + `acme-tls/1`, minimum TLS 1.2.
- **Security headers.** `Permissions-Policy: none` is not valid syntax, so browsers ignored it; the default now denies camera, microphone, geolocation, payment and usb (`SecurityConfig.PermissionsPolicy` overrides it). `X-XSS-Protection` is `0` instead of `1; mode=block`, which could be abused for cross-site leaks (OWASP recommendation).

### Performance
- Resource list: the query string is read in one pass against the Resource's precomputed parameter names, instead of up to 21 lookups per filterable field (7 operators × 3 spellings).
- Request ID: a byte loop replaces the per-request regexp, and the response header is written with a pre-canonical key.
- `ClientIP` / `Protocol` no longer format the peer IP and parse it back on every call.
- CORS: no `url.Parse` per request; header values are built once.
- Rate limit middleware: one key lookup per request instead of two (one allocation less).
- Resource L1 cache and bounded `MemoryCache`: a full cache evicts a batch instead of a single entry, so an insert no longer costs a sort / two full scans under the lock. The JWT in-memory revocation store purges expired JTIs once a minute instead of on every revoke.
- WebSocket: frame headers are read into stack buffers, and large payloads are written without copying them into a new frame.

### Fixed
- BLinq SQL aggregates (`Sum`, `SumInt64`, `Avg`, `Min`, `Max`) failed with "cannot scan NULL" when no row matched, because SQL returns NULL for an aggregate over an empty set. They now return 0.
- CORS allowlists never matched origins with a port or a single-label host (`http://localhost:3000`, `https://app.example.com:8443`, `http://localhost`): an origin validator rejected them before the lookup. Matching is now exact on the normalized origin (case and trailing slash).

### Changed
- `nitrogen new --fleet` runs **NATS JetStream** (Apache-2.0) and **Valkey** (BSD-3) instead of RabbitMQ and Redis 7 by default. `--broker rabbitmq` keeps the previous broker.
- Generated workers pick the broker with `nitro.QueueFromEnv()` (`NATS_URL`, `RABBITMQ_URL`, `KAFKA_BROKERS`, `NITRO_QUEUE`) instead of a hard-wired `NewRabbitQueue`; their config no longer carries a `RabbitMQ` block. A standalone `nitrogen new --worker` still writes `RABBITMQ_*` to `.env`.

### Fixed
- Generated `go.mod` files required `pkg/v2 v2.0.0` and `go 1.25.0`, so new projects started on an old framework (no `QueueFromEnv`, no Valkey helpers) and the fleet `go.work` broke after `go mod tidy`. They now require the release the CLI belongs to (`cmd/nitrogen/framework_version.go`, checked by `scripts/release.sh`) and `go 1.26.0`, the floor of the v2.2 modules.

## [2.2.0] - 2026-10-30

### Added
- **Valkey.** `nitro.ValkeyConfig` / `ValkeyConfigFromEnv` / `NewValkeyClient` / `ValkeyClientFromEnv`, plus `ValkeyCache`, `ValkeySessionStore` and `NewValkeyBreakerStore`. Valkey (BSD-3, the fork of Redis 7.2) speaks RESP, so these run on the go-redis client and the existing Redis adapters; `VALKEY_*` variables fall back to `REDIS_*`. Covered by a live test against `valkey/valkey:8` (`NITRO_TEST_VALKEY_ADDR`).
- `nitrogen install valkey`: env, docker-compose service (`valkey/valkey:8-alpine` with healthcheck) and `cmd/server` wiring.

### Changed
- The `cmd/server/main.go` that `nitrogen install` writes wires the L2 cache with `nitro.ValkeyClientFromEnv()` (reads `VALKEY_ADDR`, then `REDIS_ADDR`) instead of an inline go-redis client. `nitrogen install valkey|redis` also upgrades the inline `REDIS_ADDR` block earlier versions wrote. Generated apps need the `pkg/v2` release that ships this (the CLI is tagged after the libraries, so a released `nitrogen` always finds it).

### Fixed
- **SSE did not stream.** `SSEHandler` / `SSECreate` wrote events into the buffered fasthttp response, so the client received nothing (not even headers) until the handler returned, and then every event at once. The handler now runs in a body stream writer and each event is flushed as it is sent; a failed `Send` means the client disconnected. Because the SSE handler now runs after the route handler returns, it must not use the request `*Ctx`: copy what it needs first and use `context.WithoutCancel(c.Context())`.
- `SendRaw` wrote multi-line data as a single `data:` line, which ended the event at the first newline and corrupted the stream. Each line is now its own `data:` line, as the SSE spec requires.

## [2.1.1] - 2026-10-28

### Security
- Bump `github.com/rabbitmq/amqp091-go` v1.10.0 → v1.16.0 (GO-2026-6502, GO-2026-6503, GO-2026-6700) in `pkg`, `adapters/amqp`, `data/*` and the examples.
- Bump `github.com/quic-go/quic-go` v0.59.0 → v0.59.1 in `benchmarks` (GO-2026-5676).

### Fixed
- Data race between a pooled `*FastCtx` used as `context.Context` and `database/sql` (`Rows.awaitDone` calls `Done()` from its own goroutine, possibly after the request context was reset for the next request). The request context is now stored atomically.
- `locale.SetLocale("")` pinned the locale to `en-US` instead of clearing the override (as documented), so `NITRO_LOCALE` / `LANG` were ignored afterwards.
- `AsyncLogger.Flush` could return before the last dequeued entry was written, and loggers derived with `AsyncLogger.With(...)` wrote through the parent logger, dropping their attributes.
- `cmd/nitrogen` tests used `t.Chdir` (Go 1.24+) in a `go 1.22` module, failing `go vet`.
- Flaky `adapters/nats` test: `TestNATS_RetryThenDeadLetter` read `Stats` before the failure was counted (the DLQ handler can run first).
- A 41 MB example binary (`examples/v2/queue/queue`) was committed; it is untracked and the `examples/v2` binaries are ignored.

## [2.1.0] - 2026-10-26

### Added
- **NATS JetStream and Kafka queues with zero configuration:** new modules `adapters/nats` and `adapters/kafka` (`nitro.NewNATSQueue` / `nitro.NewKafkaQueue`). `nitro.QueueFromEnv()` now selects RabbitMQ (`RABBITMQ_URL`), NATS (`NATS_URL`) or Kafka (`KAFKA_BROKERS`), or `NITRO_QUEUE=…` explicitly; streams, topics, durable consumers and consumer groups are created on first use; retries with backoff and `<queue>.dlq` dead letters; in-memory fallback while the broker is down. `nitrogen install nats|kafka` writes env + docker-compose. Opt out of the clients with `-tags nitro_nonats,nitro_nokafka`.
- **In-process pooling fallback for every engine:** MySQL / MariaDB / SQL Server now bound open connections by default (`max(10, 4×CPU)`, `NITRO_DB_MAX_CONNS=0` restores unlimited) so bursts queue in the process instead of exhausting `max_connections`; SQLite files get `busy_timeout(5000)` + WAL + `BEGIN IMMEDIATE` and a pool of 4 (concurrent writers queue instead of failing with `database is locked`); PgBouncer mode turns on automatically for DSNs on port 6432. Docs list the recommended external pooler per database.
- **`examples/v2`:** resource-crud, transactions, business-commands, queue, cache and a CLI-generated Clean Architecture app (`cli-shop`) — all tested without Docker.
- CI job `brokers` (real Kafka + NATS) and `make test-brokers`.
- **Ambient transactions:** `db.InTx(ctx, fn)` / `store.InTx` / `nitro.InTx(ctx, db, fn)` carry the transaction in `ctx` — every BLinq Store, repository or Resource on the same database called with that `ctx` joins it; nested calls join the outer transaction. `nitro.AfterCommit` / `nitro.AfterRollback` run side effects only after the outcome is known; `db.InTxRetry` retries deadlocks / serialization failures. `db.Tx(ctx, func(tx *DB))` keeps working on top of it (and a nested `tx.Tx` now joins instead of failing with "no pool").
- **Atomic Resource writes by convention:** with a BLinq repository, a Resource with write hooks runs load + `Before*` + SQL + `After*` + `OnMutate` in one transaction (a hook error rolls the write back); `Commands` run in one transaction too and answer after `COMMIT`. New hooks `BeforeDelete` and `AfterCommit`; opt out with `ResourceConfig.NoTx`. Transient conflicts answer 409 `{"code":"tx_conflict","retryable":true}` (`domain.TxConflictError`, `nitro.IsRetryable`; MySQL 1213/1205 registered by the driver).
- **PgBouncer mode:** `?pgbouncer=true` in the DSN, `NITRO_DB_PGBOUNCER=1` or `PoolConfig.PgBouncer` switch pgx to the simple protocol (no named prepared statements) and run migrations over `DATABASE_DIRECT_URL` (or without the session advisory lock, with a warning).
- **Pool sizing from env for every engine:** `NITRO_DB_MAX_CONNS`, `NITRO_DB_MIN_CONNS`, `NITRO_DB_MAX_IDLE_CONNS`, `NITRO_DB_CONN_MAX_LIFETIME`, `NITRO_DB_CONN_MAX_IDLE_TIME`; `database/sql` engines now keep 10 idle connections and recycle them (30 min lifetime / 5 min idle) instead of Go's 2-idle default.
- **Queue fallback:** `nitro.QueueFromEnv()` — RabbitMQ when `RABBITMQ_URL` is set, in-memory otherwise; while the broker is down, subscribed queues are processed in memory and other messages are buffered and re-published in order when it returns (`nitro.NewFallbackQueue`). The in-memory queue applies backpressure (`PublishTimeout`, default 1 s) instead of failing as soon as its buffer is full.
- **Shared L2 read-through for Resources:** with `app.SetCache(nitro.RedisCache(…))`, `GET /:id` and list pages are read from and stored in Redis (all replicas share them); a failing Redis is bypassed for 30 s and reads go to the database. `nitro.L2CacheRepo` for explicit use.
- Mobile BFF device tracking is real: `nitro.DeviceStore` (in-memory default, pluggable), `MaxDevicesPerUser` enforced, `GET/DELETE {prefix}/devices`.
- `nitro.AsResourceRepository`: generated handlers take it instead of `*sqladapter.Store` (no infrastructure import in the handler layer).

### Fixed
- `nitro.FillStringFrom` panicked (HTTP 500) with a nil optional foreign key (`*nitro.UUID`), the pattern recommended for denormalized names.
- `nitrogen make:usecase` rewrote the scaffolded `usecase/<x>/repository.go` and dropped `Filter.Q`, breaking the generated handler and repository.
- Generated app README said "Nitro v1" and `go run .` (the server lives in `cmd/server`).
- `StoreRepo` / reflect repositories overwrote the whole entity with the reloaded row after Create/Update, wiping non-column fields (`db:"-"`, e.g. a nested `Items` slice) before `After*` hooks and the response — the "parent + items in AfterCreate" pattern silently inserted nothing.
- With an App cache (`SetCache`), Resources disabled the in-process cache but never read from the App cache: every read hit the database.
- `MemoryCache` / `LRUCache.Set` with `ttl <= 0` expired the entry immediately (Redis applied its default); now the 5-minute default applies. `MemoryCache` sweeps expired entries when unbounded and no longer takes a write lock on every miss.
- Gateway cache invalidation computed a wrong table for writes with irregular spacing (`INSERT\n  INTO t`), leaving stale cached SELECTs.
- RabbitMQ publisher held the client mutex while waiting for the broker confirm (all publishes serialized) and publish-only processes never reconnected after a broker restart.
- Async logger batch loop used a bare `break` inside `select` and spun through the remaining iterations.
- GitHub OAuth fetched `/user/emails` from api.github.com even when `UserInfoURL` pointed to GitHub Enterprise.
- `locale`: POSIX `C`/`POSIX` locales resolved to `"c"`; now fall back to `en-US`.
- CLI: generated code uses `sqladapter.StoreFor[T](db)` (table by convention) as the docs prescribe.

### Removed
- Unused and broken code: the `cache/` module (could not cache structs; superseded by `adapters/cache` + `nitro.MemoryCache`/`RedisCache`), `usecases.CacheMiddleware` (never stored responses) and the deprecated `usecases.Remember`, the unused job dispatcher (`usecases.Dispatcher`, `domain.Job*`, `domain.ErrEmptyQueue`, `adapters/queue`), `adapters/json` + `ports.Serializer`, and dead helpers reported by staticcheck (U1000).

## [2.0.10] - 2026-10-19

### Changed
- **SQL drivers are opt-out via build tags:** `data/adapter/sql` used to link MySQL, SQL Server and SQLite (pure-Go modernc) into every binary, Postgres-only apps included. Default builds are unchanged; build with `-tags nitro_nosqlite,nitro_nomysql,nitro_nomssql` to drop the unused ones (several MB per binary). Opening an excluded driver fails with an explicit hint instead of `sql: unknown driver`. The MySQL deadlock detector used by `IsRetryable` is registered by the MySQL driver file.

## [2.0.9] - 2026-10-19

### Added
- **Row locking in BLinq:** `query.ForUpdate()`, `ForShare()`, `SkipLocked()`, `NoWait()` — `SELECT … FOR UPDATE SKIP LOCKED` on Postgres/MySQL 8, `WITH (ROWLOCK, UPDLOCK, READPAST)` hints on SQL Server, ignored on SQLite (database-level locking). The building block for multi-consumer job queues, transactional outboxes and reservations without raw SQL. Copy-on-write like the rest of the DSL; rejected with GROUP BY/DISTINCT. Covered by compile tests per dialect and a Postgres integration test with two concurrent consumers.

## [2.0.8] - 2026-10-19

### Fixed
- **Lowercase request headers were invisible** (`c.Header("Authorization")` returned "" for `authorization: Bearer …`): the server disabled header-name normalization, so lookups became case-sensitive. HTTP field names are case-insensitive (RFC 9110 §5.1) and Node `fetch`, browsers over HTTP/2 and most proxies send lowercase names — every JWT request coming through a BFF/proxy was rejected with 401. Normalization is back on; regression test runs a real server with raw lowercase/uppercase headers.

## [2.0.7] - 2026-10-19

### Added
- `ResourceConfig.DefaultSort` (e.g. `"-created_at"`): ordering applied when the request has no `?sort`, so audit logs and feeds are newest-first without every client remembering it. An explicit `?sort` still wins.

## [2.0.6] - 2026-10-19

### Added
- **Resource hooks can reach the request:** `BeforeWrite`/`BeforeCreate`/`BeforeUpdate`/`AfterCreate`/`AfterUpdate`/`AfterDelete`/`OnMutate` only received a bare `context.Context`, so they could not read the tenant, the authenticated user, the IP or headers (needed for audit trails, per-tenant side effects, outbox events). Resource handlers now attach the request; read it with `nitro.RequestFrom(ctx)` (or `domain.RequestFrom`).

## [2.0.5] - 2026-10-19

### Added
- **`Store.CountBucketsWhere(ctx, col, buckets, preds...)`**: time-series counts in a **single query** (`COUNT(CASE WHEN …)` per bucket, scanning only the overall window), scoped by any predicates — tenant, status, soft delete. `CountBuckets` ran one query per bucket and could not be filtered, so it was unusable for multi-tenant dashboards. Works with numbered (`$n`) and positional (`?`) placeholders; covered by Postgres (integration) and SQLite tests.
- `query.DayBuckets(n, now)` and `query.HourBuckets(n, now)` next to `MonthBuckets`.

## [2.0.4] - 2026-10-19

### Fixed
- **Resource PATCH lost updates:** the merge path wrote every column back, so a value changed concurrently (another request, a worker, another service sharing the table) between the read and the write was silently reverted — including `readonly` columns. PATCH now writes only the fields the request changed (+ `updated_at`), and nothing when nothing changed. New optional `domain.ResourcePartialUpdater`, implemented by the pgx/sql stores and forwarded by the Resource cache. PUT/replace mode is unchanged. Covered by a Postgres integration test (`-tags integration`, `NITRO_PG_DSN`).
- **`nitrogen make:middleware` generated code that did not compile** (`return c.Next()` — `nitro.Ctx` has no `Next`). The template now returns `nil` and documents the chain contract.

### Added
- `nitro.Slugify` ("Café & Cia. São Paulo" → `cafe-cia-sao-paulo`) and `nitro.FoldAccents`, plus `transform:"slug"` / `transform:"unaccent"`.

## [2.0.3] - 2026-10-19

### Fixed
- **BLinq/data codegen ignored `func (T) TableName() string`** and emitted the conventional table (e.g. `organizations` for a model whose runtime table is `app_organizations`), so typed queries hit the wrong table. A literal `TableName()` is now honored; `//nitro:table=` still wins.
- **`nitrogen version` always printed 2.0.0**: it now reports the module version stamped by `go install …@vX.Y.Z` (local builds report `-dev`).

## [2.0.2] - 2026-10-19

### Fixed
- **`go install github.com/rodrigocelsius/go-nitro/cmd/nitrogen/v2@…` failed** ("go.mod … must not contain replace directives"): the CLI module now has no `replace`; local development uses `cmd/nitrogen/go.work`.
- **`scripts/release.sh` rejected every version except v2.0.0**: the internal-require check grepped test fixtures recursively. It now checks each module's own `go.mod` and tags the CLI after the libraries it depends on.

## [2.0.1] - 2026-10-19

### Fixed
- **`nitrogen make <model>.go --data` generated code that did not compile** when a column used a Nitro JSONB wrapper (`nitro.Attrs`, `nitro.StringSlice`, `nitro.JSON[T]`): the `nitro` package was referenced without an import. JSONB columns now map to plain Go types in the DSL (`map[string]any`, `[]string`, `any`) and any other qualified column type gets its import emitted.
- **Columns typed with a model-package type** (e.g. `map[string]Address`) produced undefined identifiers in the `modelgen` package; they now fall back to `Field[any]`.
- **Embedded base structs declared in a sibling file were ignored** by the BLinq/data codegen: their fields (e.g. a shared `InstanceID`) were missing from the metamodel. Embeds are now resolved across the package, recursively.
- **`nitro.HardModel` / `nitro.TenantModel` embeds were not recognized** by codegen: a `HardModel` struct got a phantom `deleted_at` soft-delete column, and `TenantModel` did not expose `tenant_id`.
- **Abstract base structs became tables:** a struct only used as an embedded base (without `//nitro:table=…`) no longer generates a metamodel/table.
- **`nitrogen new` / `install` wrote absolute `replace` paths** (`=> /home/user/...`) into `go.mod`, breaking Docker builds, CI and other machines. Local Nitro replaces are now relative to the module (`=> ../../go-nitro/pkg`).

## [2.1.1] - 2026-10-28

> Versioning was reset: the first published release of this repository is **v2.0.0** (module path `github.com/rodrigocelsius/go-nitro/.../v2`). Entries below the 2.0.0 section describe the code's earlier internal history.

### Security
- **Resource mass assignment of system fields:** `ID`, `CreatedAt`, `UpdatedAt` and `DeletedAt` are now server-owned on create/update (a client could choose the primary key — overwriting another tenant's row with `MemoryRepo` — back-date timestamps, or create soft-deleted rows). `readonly`/`computed` tags inside embedded structs are honored.
- `MemoryRepository.Create` returns 409 on a duplicate ID instead of overwriting the row. New `SafeMap.SetIfAbsent`.

### Fixed
- **SQLite apps failed on the second boot** (`MigrateUp`: `Scan error … "applied_at"`): SQLite now stores `applied_at` as RFC 3339 text, and `applied_at` is read tolerantly (also fixes databases written by the old runner and MySQL without `parseTime`).
- **`go run ./cmd/server` could not open the DB** (`missing DSN`) although `.env` had it: generated `config.Load` calls `nitro.LoadDotEnv()` first; `nitrogen install` upgrades older `config.go`; the `missing DSN` error points at an unloaded `.env`.
- **CLI: a second `make:scaffold` broke the build** — the usecase import was not added to `routes.go`, `Register<Type>` was not wired in `main`, and the generated test called `Register`. Imports are now added with `go/parser`; mixed CA and `--resource` scaffolds compile.
- **CLI: migrations generated in the same second shared a version** (duplicate key in `MigrateUp`); new `migration.NextMigrationVersion`.
- **CLI: `nitrogen routes` / `nitrogen openapi` found nothing without `--dir`** (the default root `.` was skipped as a hidden directory).

### Changed
- **405 Method Not Allowed:** a request whose path is registered only for other methods now gets `405` with an `Allow` header instead of `404` (e.g. `POST` on a Resource with `Only: List, Get`). Unknown paths still return 404. New `domain.ErrMethodNotAllowed`.
- **One log format for HTTP and DB:** `NITRO_LOG_FORMAT=text|json` and `NITRO_LOG_LEVEL` drive both the access log and the DB gateway. The text access log is tagged by status (`[INFO]`, `[WARN]` 4xx, `[ERROR]` 5xx — was always `[DEBUG]`); JSON access lines carry `level` and `msg` like slog. DB gateway text lines share the access-log layout.
- **Per-query DB logs moved to DEBUG**; queries at or above `NITRO_DB_SLOW_MS` (default 200 ms, `gateway.WithSlowQuery`) log at WARN as `db slow query`.

### Security (auth & HTTP hardening)
- **JWT TTL defaults:** `NewAuth` without `AccessTokenTTL`/`RefreshTokenTTL` minted tokens that expired at issuance (while answering `expires_in: 900`); zero TTLs now use the documented 15 min / 7 days, and `expires_in` reflects the real TTL.
- **AuthRoutes:** e-mails are case-insensitive (`Ana@x.com` ≡ `ana@x.com`, no duplicate accounts); `MemoryUserStore.Create` claims the e-mail atomically; passwords over 72 bytes (bcrypt limit) are rejected with 422; store/hash failures are a generic 500 instead of "409 EMAIL_EXISTS" with the internal error text; per-IP rate limit (`DefaultAuthRateLimit` = 20/min, `Auth.WithRateLimit`); new `POST /auth/logout` revokes the refresh and bearer tokens.
- **Content-Disposition** (`c.File`/`c.Attachment`/`c.CSV`): control characters, quotes and backslashes are dropped, `/` neutralized, and non-ASCII names get an RFC 6266 `filename*` (UTF-8).
- `golang.org/x/net` → v0.60.0 in every module (GO-2026-6617, GO-2026-6612 reachable from `net/http` users).

### Performance
- **Telemetry is a no-op when nothing exports** (no OTLP endpoint / `NITRO_OTEL_STDOUT`): the SDK and HTTP tracing middleware are skipped (~3.4× cheaper hello-world request: 5.6 µs/70 allocs → 1.7 µs/9 allocs).
- **Hello world binary 28.0 MB → 13.5 MB** (9.2 MB with `-s -w`): the OTLP protobuf exporters (~13 MB each) moved to `adapters/otel/v2/otlp`, imported by CLI-generated apps; a startup warning fires if `OTEL_EXPORTER_OTLP_ENDPOINT` is set without it. Generated Makefile/Dockerfile and `nitrogen build` use `-trimpath -ldflags="-s -w"` (`nitrogen build` also targets `./cmd/server` in the CA layout; `--debug` keeps symbols).
- Resource request path: cached reflect field lookups (`domain.FieldByName`), cached query-param / wire-name variants, allocation-free timestamp defaults, single-allocation `UUID`/`DateTime` JSON, shape-based `DateTime` parsing (SQLite scans no longer allocate a parse error per column). In-process: Memory list −49% (493 → 120 allocs), create −32%, SQLite list −17%, SQLite filtered list −32%.
- **BLinq `PaginateCollect` skips `COUNT`** when the page is short (the total is exact); full or past-the-end pages still count.

### Fixed (telemetry)
- **OTLP export never worked with the current SDK:** `resource.Merge` failed with "conflicting Schema URL" (SDK semconv vs v1.24.0), silently disabling telemetry. The service name is now merged schemaless.
- Incoming W3C `traceparent`/`tracestate`/baggage are extracted, so HTTP spans join the caller's trace (propagator installed with the SDK).

### Added
- **`sqladapter.StoreFor[T](db)`**: `StoreOf` with the table name from the shared convention (`TableName()` or snake_case plural).
- **`nitrogen openapi` emits schemas** for Resource routes from the model struct: `<T>` (server-owned fields `readOnly`), `<T>Input`, `<T>Patch`, `<T>List`, an `Error` envelope on 4xx/5xx, exact success codes (201 create, 204 delete) and list query params. `codegen/openapi`: `AddSchema`, `UseErrorSchema`, `RefSchema`, `RouteInfo.ResponseSchema` / `SuccessStatus`.
- **`nitrogen doctor` compiles the project** (`go build` + `go vet`) and fails when it does not build; `--no-build` skips it.
- **CI `examples` job** (every example: `go mod tidy -diff`, vet, tests) and `make test-examples`; all example `go.mod` files tidied (`blinq-extras` was missing replaces).

## [2.0.0] - Unreleased

### Breaking / migration
- **Module path:** the repository is now `github.com/rodrigocelsius/go-nitro`; every module carries the `/v2` suffix (`github.com/rodrigocelsius/go-nitro/pkg/v2`, `.../adapters/fasthttp/v2`, …). Update imports. Nested modules are tagged `<dir>/v2.0.0` (see `RELEASING.md`, `scripts/release.sh`).
- **WebSocket:** same-origin by default; set `WSConfig.AllowedOrigins` / `CheckOrigin` for cross-origin clients. Messages are capped at `WSConfig.MaxMessageSize` (default 1 MiB).
- **Tenant header:** `X-Tenant-ID` is ignored unless `TenantConfig.AllowHeader` is explicitly true.
- **`SetupPprof(app, mws...)` and `Dashboard(prefix, mws...)`** require auth middleware in production (they panic otherwise).
- **IP allow-list:** an empty list now denies everyone (was: allow everyone).
- **`ClientIP()`** uses the rightmost untrusted `X-Forwarded-For` entry and only honors forwarding headers from trusted proxies (`SetTrustedProxies`).
- **OIDC/Keycloak:** issuer and audience are required (opt out with `AllowAnyAudience`), `exp` is mandatory, only RS256/384/512 accepted.
- **Auth usecases:** login/OAuth reject inactive users; `RefreshToken` re-validates the user and rotates the pair.

### Security
- Per-key bounded sliding-window rate limiter (fail-closed on overflow); no unbounded key growth.
- WebSocket: Cross-Site WebSocket Hijacking origin check, frame-size limits, unmasked/oversized control frames rejected, panics in callbacks recovered.
- Tenant IDOR: `Update` re-stamps the tenant so the owner cannot be changed via mass assignment.
- BFF cache: keys isolated per `Authorization` + tenant; responses with `Set-Cookie`/`private`/`no-store` are never cached; bounded entries and upstream body size.
- pprof: capped profile duration, one concurrent profile. Keycloak admin client escapes path segments. JWKS decode limited to 1 MiB.
- Data race fixed in `Server` start/shutdown. CI: per-module matrix, `-race`, gofmt, `govulncheck`, Dependabot.

### Performance
- Per-request map allocation removed from the router (`Ctx.SetRoute`): `/ping` 400 B/4 allocs → 48 B/1 alloc.
- JSON bind skips the extra `map[string]any` decode when the type has no `default:` tags (`/echo` 31 → 9 allocs, ~2.2× faster in-process).
- `c.JSON` reuses a pooled encoder+buffer; `UUID.String` formats on the stack (request IDs stay time-ordered UUIDv7); access-log timestamp cached per second.
- HTTP, same machine, 1 core server: `/echo` 66k → 79k req/s (+19%), `/ping` 103k → 106–114k.

### Conventions & migration (2.0.0)
- **Config errors are deferred, not panics:** misconfiguration in the chain is collected and returned by `app.Err()` / `Listen`. Must-style panics remain only in pure constructors.
- **Multi-tenant by convention:** models with a `tenant_id` column are auto-scoped; tenant claim names `tenant_id`, `tenantId`, `tid`, `org_id`, `organization_id`; opt out with `NoTenantScope`.
- **Client IP by convention:** private/loopback peers are trusted by default (`Config.TrustedProxies` to override); rate limiting uses `c.ClientIP()`.
- **Chainable app middleware:** `app.CORS()`, `app.Compress()`, `app.Timeout()`, `app.RateLimit()`, `app.ETag()`, `app.ResponseTime()`; new `nitro.Skip`, `BasicAuth`, `APIKeyAuth`, `RedirectHTTPS`.
- **UUIDv7:** request IDs/`uuid.New` are v7; generator stays monotonic when the clock steps backwards and uses one entropy read per millisecond.
- **Env by convention:** `nitro.New()` reads `NITRO_ENV` when `Config.Env` is unset; new `nitro.ParseEnv`; CLI templates no longer hard-code `EnvDevelopment`.
- **Query binding by convention:** untagged scalar fields bind from `?snake_case` (`c.BindQuery`, `nitro.Handle`).
- `app.Resource(&M{}, nitro.NewMemoryRepo[M]())` accepts a memory repo directly (`AsResourceRepository`); previously only `AdaptRepo`/`nitro.Resource` worked.
- **Resource filters:** `<field>_gt|gte|lt|lte|contains|icontains` on any `Filterable` field; the in-memory repo now honours operators, `FilterRules`, snake_case names and embedded `nitro.Model` fields, and sorts numbers numerically.
- **CI:** `sql-integration` (Postgres/MySQL/MariaDB/SQL Server; `NITRO_SQL_REQUIRE=1` fails instead of skipping) and `fuzz-smoke` jobs. Docs: `cache.md`, `production.md`. `nitrogen doctor` flags stale `modelgen`.
- **CLI:** generated Go is gofmt-formatted; `make:scaffold --tenant`; a second `--resource` scaffold is now wired into `main`; memory scaffolds emit a CRUD test; AI rule files (`ai:init`) carry the v2 conventions. New examples: `cli-shop`, `conventions`.
- Removed duplicate/deprecated names and their replacements: see [`docs/guide/conventions.md`](docs/guide/conventions.md). Executable contract: `pkg/coc_contract_test.go`.

### Added (this release)
- `c.Detach()`: request-scoped `context.Context` that is safe to use after the handler returns (the `*Ctx` itself is pooled; never retain it).
- `nitro.Adapt` / `nitro.AdaptFunc`: mount any `net/http` handler (e.g. `promhttp`).
- `nitro.ProblemDetails()` / `usecases.ProblemDetails()`: opt-in RFC 9457 (7807) `application/problem+json` error handler (`Config.ErrorHandler`); never leaks internal errors.
- `nitro.Handle[In, Out]` typed handlers (path/query/body binding + validation), `nitro.Empty`; `nitro.Deprecated` (Deprecation/Sunset/Link headers). Docs: [`docs/guide/typed-handlers.md`](docs/guide/typed-handlers.md).
- `benchmarks/`: reproducible HTTP comparison (`run.sh`) against fasthttp/Fiber/Gin/Echo/chi/net/http; in-process `Perf*` benchmarks. See [`docs/guide/performance.md`](docs/guide/performance.md).
- `LoggerConfig.Async` now batches writes (one syscall per ≤64 KiB); `LoggerDropped()` counter.
- `nitro.RegisterPlural` and built-in irregular plurals (`Person → people`, `Child → children`) for the resource-path convention.
- AI docs condensed (`AI.md`, `CLAUDE.md`); BLinq is the default but other stacks are no longer "refused".


### Added
- **Shared-schema multi-tenant Resource:** `Claims.TenantID` / `c.TenantID()`, `nitro.TenantMiddleware`, `ResourceConfig.TenantScope` + `TenantFromCtx` / `FillTenantID` (List filter, Get/Update/Delete check, Create stamp). Example: `examples/v1/resource-tenant-scoped`. Docs: [`docs/guide/resource-security.md`](docs/guide/resource-security.md).
- **Optional `json`/`db` model tags:** fields without an explicit tag default to snake_case of the Go field name (independently for the JSON key and the DB column); explicit tags keep taking priority, zero behavior change for fully-tagged models. Runtime rename engine: `usecases/jsontag` (used by `c.OK`/`c.Created`, `nitro.Parse[T]`/`c.BodyJSON`, PATCH); persistence fallback in `data/adapter/pgx`; `codegen/json` fast path (`AppendJSON`) updated to match. Docs: [`docs/guide/models.md`](docs/guide/models.md).
- **Resource DX:** `nitro.FillStringFrom` for denormalized fields in `BeforeWrite`; BLinq/pgx store aggregation helpers (`CountAll`, `CountBuckets`, …).

### Fixed
- **`AdaptRepo` / `CacheRepo` QueryableLister:** only advertise `ListQuery` when the inner repo implements it, so MemoryRepo + `TenantScope` / FilterRules still post-filter in Resource List (IDOR).

### Changed
- **Release branding:** Nitro / `nitrogen` banner and CLI report **2.0.0**.

## [pre-repo 2.0.0 line] - 2026-08-28

### Added
- **Business Resource:** `ResourceConfig.Commands`, `Queries`, and `Rules` on top of existing CRUD (`nitro.Cmd`, `nitro.Q`, `nitro.Rules`, `nitro.Page`).
  - Item commands: `POST /:id/{name}`; collection commands: `POST /{name}`; queries: `GET /queries/{name}`.
  - Conditional `.When(fn).Roles(...)` on commands; global rules before item commands.
- **Examples:** `examples/v1/order-business` (commands + multi-entity usecase), `examples/v1/resource-aftercreate` (`AfterCreate` hook).
- **Docs:** [`docs/guide/business-resource.md`](docs/guide/business-resource.md), [`docs/guide/resource-hooks.md`](docs/guide/resource-hooks.md).

### Changed
- **Release branding:** Nitro / `nitrogen` banner and CLI report **2.0.0**.

## [1.4.1] - 2026-08-26

### Changed
- **Release branding:** Nitro / `nitrogen` banner and CLI report **1.4.1**.
- **Fase 6 (maintenance):** dependency bumps (fasthttp `v1.73`, OTel `v1.46`, go-redis `v9.22`, `x/crypto` ≥`v0.54`, oauth2; `go 1.25` on touched modules); split `pkg/nitro.go` into `errors` / `middleware` / `bff` / `app_routes` / `resource`; BLinq `MaxPlaceholders` + `CreateMany` multi-row without RETURNING + quoted upserts + `Order.Dir` validation; more Keycloak/cache/SafeMap/CLI e2e tests.
- **Fase 5 (API/DX):** `Resource()` computes `toOpts` once; deprecate `ResourceOpts` helpers / `SerialID` / package-level `OK`·`Created`; `ConfigOf` no longer `os.Setenv`; not-found without substring matching; CLI unknown flags rejected + scaffold `--force` + migration dedupe + `UserID`→`user_id`; OTel `SpanKindServer`, `http.route` template, `request.id`, ≥500 as error.

### Security / reliability (Fases 1–4, shipped in tree)
- JWT HS256 + issuer/audience hardening; AMQP reconnect + panic recover on workers; Gateway cache key fix; MemoryRepo/SafeMap race fixes; rate-limit XFF rightmost-untrusted; access-log JSON escaping; migration advisory lock + `WithRetry` for deadlocks.

## [1.4.0] - 2026-08-24

### Added
- **AI / BLinq compliance:** policy *unspecified ORM ⇒ BLinq* + **Resource-first** shape (`app.Resource` + `routes.go`, minimal main/handler/repo/usecase) in `AGENTS.md`, `AI.md`, Cursor rules, playbooks, and `ai:init` templates; pasteable `.cursor/prompts/nitro-blinq.md`; `nitrogen doctor` warns on GORM/sqlx/sqlc without opt-out and on SQL apps missing `modelgen` / `StoreOf`.
- **Example `cleanarch-blinq`:** regenerated with `make:scaffold … --resource` (CA folders + BLinq `app.Resource`, thin `main` / `routes.go`).
- **Resource list anti-DoS:** `ResourceConfig` / `ResourceOpts` fields `DefaultPerPage`, `MaxPerPage` (default 100), `MaxPage`, `MaxFilters` (16), `MaxFilterValueLen` (200), `MaxInMemoryFetch` (2_000). List clamps `?page` / `?per_page` and truncates filter values.
- **`nitro.RateLimitWith(max, window, keyFunc)`** plus `IPKeyFunc` / `APIKeyKeyFunc` / `CompositeKeyFunc` / `HeaderKeyFunc` for keyed buckets (e.g. IP + `X-API-Key`).

### Ergonomics (Phases 0–5)

One happy path from empty repo to filterable CRUD + SQL:

```bash
nitrogen new shop --module github.com/acme/shop
nitrogen install sqlite   # or postgresql | mysql | …
nitrogen make:scaffold Product name:string price:float64 active:bool --resource
nitrogen up
```

Docs and AI playbooks now point at **`sqladapter.OpenEnv` / `platform.Open`**, CLI lifecycle (`up` / `down` / `doctor --db` / `seed` / `openapi` / `install auth-*`), and Go **1.25+** for SQL adapters. See `ERGONOMICS_ROADMAP.md` and [`examples/README.md`](examples/README.md).

- **Multitenant helpers:** `nitro.TenantModel` (Model + `tenant_id`), `nitro.Attrs` (`JSON[map[string]any]`), `nitro.FieldDef` + `ValidateAttrs` for per-tenant custom fields.

- **`sqladapter.OpenTest` / `OpenTestMigrate` / `OpenTestFile`**: in-memory (or temp-file) SQLite for tests without Docker.
- **`nitrogen install sqlite`** plus `NITRO_DB_DRIVER` / `DATABASE_URL` on every SQL install. Writes `internal/platform/db.go` and wires `cmd/server`.
- **`nitrogen install auth-jwt` / `auth-keycloak`**: env keys, config fields, `internal/auth` stub, protected sample route wired in CA `main`.
- **SQL engine switch**: re-`install` upserts driver/DSN, warns on dialect migrations, comments rival compose SQL services.
- **`nitrogen openapi`**: static OpenAPI 3 JSON from route/Resource/AuthRoutes scan (`--bearer`, `-o`).
- **Dev 500 UX**: development responses include `request_id` + OTEL quiet hint (`NITRO_OTEL=0`).
- **`make:scaffold`** emits real CA handlers (`Parse`, `c.OK`), `Register(app, repo)`, Filter + pagination, BLinq repo when SQL is present, `--data` + `migrate:make` in one step.
- **`make:scaffold --resource`**: model + `app.Resource` (no CA usecase stack). `--with-seed` / `--with-factory` invoke the matching generators.
- CA List: `?q=` / `?active=` / `?sort=` / `page` / `per_page` → Filter → BLinq `WhereIf` + `OrderBy`.
- **`sqladapter.DB.Tx`**: dialect-agnostic transactions; `StoreOf` inside the callback shares the tx.
- **BLinq bulk:** `store.CreateMany` + `pgx.WithChunk`; `store.UpdateWhere`; DSL `query.InsertInto().Rows().Chunk()` and `query.Update().OmitReturning()`.
- **BLinq codegen:** pointer columns (`*string`, `*int64`, …) and `nitro.UUID` FKs emit `Field[*T]` / `Field[string]` in `modelgen`.
- **`nitrogen make:relation`**: `belongs_to` / `has_many` → FK field, `modelgen/relations_gen.go`, migration stub. Runtime: `field.BelongsTo`.
- **`nitrogen seed`**: runs `./cmd/seed` (auto-writes runner from `Seed*` + `sqladapter` when SQL is installed).
- **`make test-sql-integration`**: live CRUD smoke (Postgres, MySQL, MariaDB, SQL Server, SQLite) via Docker Compose.
- **`nitrogen up` / `down`**: compose up → wait DB → MigrateUp → run `cmd/server`; `down` tears compose down (`--volumes` optional). Flags: `--no-dev`, `--seed`, `--migrate-only`.
- **`nitrogen doctor --db`**: ping via app-module `sqladapter.OpenEnv` with actionable tips.
- **CI** `nitrogen-sqlite-smoke`: `new` → `install sqlite` → `scaffold --resource` → `up --migrate-only` → `go test` (OpenTestMigrate).
- Example `sql-tx`: parent+child in `db.Tx` via `OpenTest` (no Docker).
- Scaffold / `make:test`: real `*_store_test.go` using `OpenTestMigrate` (path-aware of `go test` cwd).
- **`install auth-jwt` / `auth-keycloak`**: sample `RequireRole` admin route.
- Example `cleanarch-blinq` uses `platform.Open` + `sqladapter.StoreOf` (same path as CLI apps).
- README / welcome / FAQ: example matrix, Go 1.25+ for SQL, deprecated-alias table.

### Changed
- **Release branding:** Nitro / `nitrogen` banner and CLI report **1.4.0**.
- **AI agent guidance:** BLinq is the **mandatory default** SQL stack for agents (`AGENTS.md`, `AI.md`, `CLAUDE.md`, Cursor rules, playbooks, `nitrogen ai:init` templates). GORM/sqlx/sqlc/raw SQL only when the user explicitly opts out of BLinq. Prefer `sqladapter.OpenEnv` / `platform.Open` + `modelgen` / `WhereIf`.
- **`make:scaffold` field tags:** `blinq:"index"` is no longer added to every scalar. Only common filter/FK names (or explicit `name:string:index`) get an index — avoids bloating migrations with indexes on `description`/`notes`/`password`/etc.
- **SQL + cache wiring:** `cmd/server` opens the DB with `sqladapter.OpenEnv` and optional Redis L2 via `REDIS_ADDR` inline — no `internal/platform/db.go` / `MaybeCache` for SQL.
- **`nitrogen doctor`**: warns when Go < 1.25 and SQL adapters are required; flags stale `*_tablename_gen.go`.
- **`nitrogen make … --data`** no longer writes `*_tablename_gen.go`. Resource CoC uses the plural of the type; custom tables: `func (T) TableName() string` on the model. Stale generated tablename files are removed on regenerate.
- Goose SQL skips `pgcrypto` for non-Postgres dialects. Migration metadata table is dialect-aware. Indexes omit partial `WHERE` on MySQL; SQL Server uses `IF NOT EXISTS` for indexes.
- Timestamp defaults are dialect-aware (`NOW()` / `CURRENT_TIMESTAMP` / `SYSUTCDATETIME()`).
- `nitro.DateTime` implements `driver.Valuer` as `time.Time` (MySQL/MariaDB/SQL Server); Scan still accepts RFC3339 and Go `time.Time.String()`.
- MSSQL pagination: `TOP (n)` for limit-only; `OFFSET/FETCH` only with a positive offset (auto `ORDER BY (SELECT NULL)` when needed).
- **Go 1.25+** required for `data/adapter/pgx` and `data/adapter/sql` (pgx v5.10).
- Integration compose binds Postgres on `127.0.0.1:15432` (avoids host port clashes).
- Docs/playbook prefer `sqladapter.OpenEnv` / `platform.Open` as the app DB entry point.

## [1.3.0] - 2026-08-10

### Added
- **RabbitMQ adapter** (`adapters/amqp`) implementing `queue.Queue` with topic exchange, prefetch, retry republish, DLQ
- **Queue DX** on facade: `NewInternalQueue`, `NewRabbitQueue`, `NewRabbitQueueFromEnv`, `Publish` / `PublishWithOptions`, `Subscribe` / `SubscribeRoute`, `WithTenantID`
- **Resilience facade**: `NewResilience`, `Execute` / `ExecuteNamed`, named circuit breakers, optional Redis store (`NewRedisBreakerStore`)
- **CLI** `nitrogen new --worker` (cmd/worker + consumer stub + health `:8081`)
- **CLI** `nitrogen new --fleet --services …` (go.work, compose, Makefile, gateway HTTP + workers)
- **CLI** `nitrogen install rabbitmq|minio`
- Guide [`docs/guide/messaging.md`](docs/guide/messaging.md) + example `examples/v1/worker-amqp`

## [1.2.1] - 2026-08-10

### Security
- **BFF**: inject Authorization / X-User-ID on the **request** (not response)
- **Web BFF CSRF**: `crypto/rand` tokens + constant-time compare; typed Secure/SameSite cookies
- **OAuth**: persist `state` in HttpOnly cookie across redirect/callback
- **JWT**: reject short secrets; refresh rotation + in-memory JTI revoke; preserve email/roles on refresh
- **Resource/SQL**: empty `Sortable` disables sort; unknown filter/sort fields ignored; `QuoteIdent` escapes quotes
- **Static**: path containment via `filepath.Rel`
- **ClientIP**: ignore XFF unless `SetTrustedProxies`; add `RemoteIP` / `SafeRedirect`
- **InternalError**: generic client message
- **Request-ID**: sanitize client-supplied values
- **PublicStack**: warn when used in production
- **CLI install**: random DB passwords; bind compose ports to `127.0.0.1`

## [1.2.0] - 2026-07-29

### Added
- **`make:usecase <Name> [OpName]`** — CRUD usecases or a single extra op; Makefile target `usecase`

### Changed
- **`nitrogen new` / `install`**: write/update only `.env` and `.env.example` (no `.env.dev`/`.stage`/`.prod`)
- Banner/CLI version: **1.2.0**

## [1.1.0] - 2026-07-29

### Added
- **CLI Clean Arch**: `nitrogen new` (default CA / `--basic` / `--microservice`) with `cmd/server` + `internal/{model,usecase,handler,repository}`, envs (`.env`/`.env.dev`/`.env.stage`/`.env.prod`), Dockerfile, Makefile, health
- **`make:scaffold`**, `make:model` (`-r`/`--resource`), `make:handler`, `make:usecase`, `make:repository`, `migrate:make`
- **`make:seeder`**, `make:factory`, `make:middleware`, `make:job`, `make:test`; `model:show`; richer `doctor`
- **`nitrogen install`** `postgresql|mariadb|mysql|sqlserver|redis` — config + env + **docker-compose**
- Listen banner with `Listening on http://…` plus automatic shutdown logs
- Project/CRUD name normalization (Go singular/plural)
- Agent docs: `AGENTS.md` (CLI first), `CLAUDE.md`, `AI.md`, `docs/guide/cli.md`
- Example `examples/v1/cleanarch`

### Removed
- `nitrogen g` / `generate resource`
- `nitrogen new --stack` / `--standard` / `--complex`
- `make:migration` (use `migrate:make`)

## [2.1.1] - 2026-10-28

### Added
- **Text/code helpers** on the `nitro` facade: `IsDigits`, `DigitsOnly`, `SplitName`, `NormalizeEmail`, `IsEmail`, `RandomDigits`, `RandomAlphaNum`, `RandomHex`, `IfBlank`, `Ptr`, `Deref`, `Contains`
- **Portable types**: `nitro.UUID`, `Date`, `TimeOfDay`, `DateTime`, `Money`, `Measure`, `Decimal`, `Latitude`/`Longitude`/`LatLng` (WGS84, `NUMERIC(12,9)` per dialect); `pkg/convert`; locale; guides + `examples/v1/portable-types`

### Changed
- **`nitro.Model`**: `ID` is `nitro.UUID`; timestamps are `nitro.DateTime` (UTC) — no longer `string`/`time.Time`
- **JSON migrations**: column type per dialect (JSONB / JSON / TEXT / NVARCHAR), not Postgres JSONB only
- **Release branding**: Nitro is **v1.0** — `examples/v1`, docs `philosophy` / `api-changelog`, `fasthttp.Version = "1.0.0"`. Old “Nitro v2” / `examples/v2` references updated; pre-1.0 APIs treated as legacy.

### Added
- **CoC / DRY sync**: `OpenEnv` / `Open("")`; `Config.EnableLogger` / `EnablePrometheus`; `app.Resource(&M{}, store)` path plural + `TableName()` from `//nitro:table=` (blinq gen); `blinq:"index"` → Filterable/Sortable; `nitrogen g resource`; store sem `AdaptStore` (`AsResourceRepository`); `c.UserUUID` / `UserInt64`
- **BodyParser form pipeline**: form/query agora aplica `default:` + `transform:` + validate (igual JSON)
- **OnRoute + Name**: `.Name(...)` dispara `OnRoute` de novo com `RouteInfo.Name`
- **Fiber-inspired HTTP DX**: `c.BodyParser` / `Parse` Content-Type-aware (JSON, form, multipart); `app.Mount`; `app.Hooks` (`OnListen`/`OnShutdown`/`OnRoute`); named-route `GetRouteURL`/`URL`; `StaticConfig{SinglePageApp}`; `c.Param`/`Query`/`Header` defaults — guides [`request`](docs/guide/request.md) · [`routing`](docs/guide/routing.md)
- **Cache DX** `nitro.Remember[T]`, `nitro.Bust` — list cache sem Get/Set manual
- **Validate** `nitro.MustValidate` — validate after `UnmarshalJSONPatch` (not after `Parse`)
- **Store** `GetBy(ctx, column, value)` — lookup por coluna sem `field.Col` manual
- **DX CoC** `nitro.Ping` / `PingTimeout`, `nitro.Me` / `App.MeRoute`, `nitro.AppInfo` / `App.Info`
- **DX CoC** `pgx.OpenFrom` + `db.Ready` (EnsureSchema + MigrateUp)
- **DX CoC** `c.CSVFrom(filename, rows, cols...)` + `nitro.JSONCell`
- **Resource** `Only` / `Except` / `Replace` — declarar subset de CRUD ou trocar um handler
- **DX-1** `nitrogen new --stack postgres,redis,keycloak` (ConfigOf + OpenWithPool/EnsureSchema + Redis + Keycloak)
- **DX-2** `nitrogen make:dto` — `{Type}Public` + `ToPublic` via `nitro:"public"` / `//nitro:public`
- **DB** `db.EnsureSchema`, `nitro.FilterActive` / `ActiveStatus` / `SoftDeleteSQL`
- **P1/P2** NamedHealth, Resource hooks/OnMutate/ExtraRoutes/Aliases, RequireRoles+bypass, BindMap, PATCH merge, RegisterBRValidators, OpenWithPool/SearchPath, config overwrite/Duration/URL — exemplo `examples/v1/resource-dx`
- **`c.CSV` / `c.Attachment` (IO-1)**: export CSV + download helper; `File` usa `filename="…"` quoted
- **Resource middleware + Group.Resource (RS-1/RS-2)**: `ResourceConfig.Middleware` / `ReadMiddleware` / `WriteMiddleware`; `group.Resource(path, model, …)` inherits group middleware
- **ConfigOf CFG-1/2/4**: nested structs (+ `env:"PREFIX_"`), `[]string` CSV, aliases `env:"A,B"`; guide [`docs/guide/config.md`](docs/guide/config.md)
- **JSONB first-class** (`nitro.JSONSlice[T]`, `nitro.StringSlice`, `nitro.JSON[T]`): Valuer/Scanner + JSON HTTP; migration codegen → `JSONB` + default `'[]'::jsonb`; tags `db:",jsonb"` / `blinq:"gin"`; AST reconhece `nitro.JSONSlice[…]`
- **`transform:` tags** (`usecases/transform`): `titlecase`/`titlecase=pt`, `digits`, `trim`, `upper`/`lower`, `camelcase`/`pascalcase`, `snake`/`kebab`, `squeezespace` — pipeline **default → transform → validate** em `Parse`/`BodyJSON`/Resource; helpers `nitro.ApplyTransforms`, `TitleCase`, `Digits`, …; exemplo `examples/v1/transform`
- **Redis cache L2** (`adapters/cache`): `NewRedisCache` / `nitro.RedisCache` (JSON + Invalidate/Clear por prefixo)
- **OIDC JWKS** (`adapters/auth/oidc`): `TokenProvider` RS256 via JWKS; flatten `realm_access` / `resource_access` → `Claims.Roles`
- **Keycloak** (`adapters/auth/keycloak`): password grant, Admin API, `nitro.NewKeycloak` + exemplo `examples/v1/auth-keycloak`
- **blinq/scan**: `sql.Scanner` support in `MapToStruct` (JSONB / custom types)
- Tag `default` / `validate:"default=…"` on bind (`Parse`/`BodyJSON`): defaults only when the JSON key is absent
- Unified Gateway bootstrap: `pgx.Open` / `DSN` / `DB.SQL()` / `DBTX()` / `StoreOf` (`NITRO_DB_QUIET=1` automatic)
- Gateway para GORM/sqlx/sqlc: `gw.Instrument`, `OpenSQL`, `AdaptDBTX` (+ exemplos `db-gorm`/`db-sqlx`/`db-sqlc`)
- Exemplo `examples/v1/blinq-extras` (MERGE / Mongo / Elastic / GraphQL / migrate); `pgx.AdaptMigrate`; `GooseFSSource`; testes pool/migrate/scan/cache/field/expr
- **BLinq Fase 11**: MSSQL `MERGE` upsert; `provider/elastic` + `elastic/client`; `provider/graphql`; `provider/mongo/driver` (submodule); `blinq/migrate` (FSSource/Runner)
- **BLinq Fase 10**: OuterRef/RawPred/JSON ops, query DX (`Any`/`All`/`After`/`Into`/`CollectTyped`), QuoteIdent + MSSQL dialect, `SuggestIndexes`, `sql.WithCache`, mongo `$lookup`, Resource `FilterRules`/`ListFilter.Op`, `provider/sql/postgres`, `BaseRepository`→`Store`
- **BLinq** (`blinq/`): DSL AST + providers (memory, SQL Postgres/SQLite/MySQL sobre Gateway)
  - Soft/Tenant, aggregations, Paginate, Join/GroupBy, Upsert, Bulk+Chunk, Inc
  - Concurrent memory (`WithConcurrency` / `WithUnordered`), `Cache`/`CacheTag` + `provider.Wrap` (hooks/telemetry)
  - Include anti-N+1 (`CollectMaps`), Exists/InQuery, `ForEach`, `provider/mongo` + `provider/api` (subset)
  - Nitro Resource: `pgx.AdaptStore` + `QueryableLister` (filtros List → BLinq)
  - Typed codegen: `codegen/blinq` (`nitrogen make … --data`)
  - Guide [`docs/guide/blinq.md`](docs/guide/blinq.md) + exemplo `examples/v1/db-blinq`
- **Validator registry** (`usecases/validator`): `NewValidator`, `Register` / `RegisterAlias` por App, `FieldContext`, `StrictUnknown` (default true)
- Custom validation messages: tags `message` / `msg_<rule>` + placeholders `{field}`, `{param}`, `{value}`, `{rule}`
- Alias `same` / `eq_field` → `eqfield`
- Validator `Options` (`StopOnFirstError`, `StrictUnknown`) + type-meta cache (`sync.Map`) — `BenchmarkValidateStruct` ~2× faster
- Example `examples/v1/validation` (CPF/CNPJ na app) + guide [`docs/guide/validation.md`](docs/guide/validation.md)
- Fasthttp optimization (6 phases): 15-28% performance improvement
- Pre-compiled middleware pipeline (9-12x faster than recursive next())
- Security headers middleware (auto-applied: CSP, HSTS, X-Frame-Options, etc.)
- RequestID middleware (UUID v7, auto-applied)
- Rate limiting middleware (sliding window + token bucket)
- Timeout middleware (cooperative + server-level)
- Recover middleware (env-aware stack traces)
- CORS middleware (preflight handling, origin validation)
- Compression middleware (gzip with sync.Pool)
- JWT middleware with token validation
- Session middleware (memory + Redis)
- Role-based access control (RequireRole)
- OAuth2 support (Google, GitHub, custom providers)
- BFF pattern (Web + Mobile configurations)
- Web BFF with cookie-based auth, CSRF protection
- Mobile BFF with device tracking, compact responses, push notifications
- Aggregation handler for fan-out requests
- Proxy handler for upstream microservices
- Gateway pattern (observability: trace, metrics, log, cache)
- Generic Repository pattern (CRUD + pagination)
- PostgreSQL adapter (pgx v5, connection pool, transactions)
- Code generation (router, data models, BLinq fields)
- Compiled router (zero-allocation dispatch)
- Health check endpoints (/health, /ready, /live)
- Resource auto-registration (CRUD routes from models)
- Graceful shutdown with signal handling
- Auto TLS (Let's Encrypt)
- Structured logging adapter
- OpenTelemetry tracing and metrics adapters

### Changed
- Data layer queries: `data/runtime` LINQ **removed** — replaced by BLinq (`blinq/query`, migrated `Store`/`Repository`)
- Validation engine moved to `usecases/validator` (facade `usecases` / `nitro` unchanged)
- Unknown validate rules now return `Rule: "unknown"` by default (`StrictUnknown`); set `false` for legacy skip
- Renamed `SetParamPublic` to `SetParam` in domain.Ctx
- Improved CORS security (rejects wildcard + credentials)
- Compress middleware skips responses under 1024 bytes

### Fixed
- `blinq/migrate`: default placeholders `$1`/`$2` (Postgres); `TIMESTAMPTZ` schema; optional `BindQMark`
- Compiled router import path (`github.com/rodrigocelsius/go-nitro/v2` → `github.com/rodrigocelsius/go-nitro/pkg/v2`)
- Auth-self example (`c.Context` → `c.Context()`)

## [0.1.0] - Initial Release

### Added
- Core HTTP framework with fasthttp adapter
- Route registration (GET, POST, PUT, DELETE, PATCH, HEAD, OPTIONS)
- Route parameters (up to 8, zero-allocation)
- Route groups with prefix and middleware
- Context API (params, headers, body, JSON, bind)
- Error constructors (BadRequest, Unauthorized, NotFound, etc.)
- Middleware system (global pre/post, route-specific, group)
- Clean Architecture patterns
