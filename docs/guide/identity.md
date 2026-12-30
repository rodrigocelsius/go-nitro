# Identity (`identity`)

**Language:** [English](identity.md) · [Português](../pt/guide/identity.md)

Accounts, sessions, MFA and roles for go-nitro apps: sign-up, e-mail verification, login and logout, password
recovery and change, e-mail change, re-authentication ("sudo"), per-device sessions, TOTP with recovery codes,
and roles/permissions/policies. It is headless (JSON only), mounted with one call, secure by default.
Example: [`examples/modules/identity`](../../examples/modules/identity/). Authorization: [authorization.md](authorization.md).

Use it for any app with its own users. `nitro.NewAuth` ([authentication.md](authentication.md)) remains for
minimal JWT setups, and Keycloak/OIDC for an external identity provider.

## Install

```bash
nitrogen new shop --module github.com/acme/shop
nitrogen install postgresql   # or sqlite; without a database, accounts live in memory
nitrogen install identity
```

`install identity` adds `IDENTITY_SECRET` (random, `.env` only), `IDENTITY_APP_URL` and `SMTP_URL` to the env
files, an `Identity identity.Config` field to the config, `internal/auth/identity.go` (setup) and
`internal/auth/roles.go` (a sample catalog), and calls `auth.SetupIdentity` in `cmd/server/main.go` before your
routes. With a SQL engine the `auth_*` tables are created at boot (idempotent). Install the database first; to
move an app from memory to SQL later, delete `internal/auth/identity.go` and run `install identity` again.

## Wiring

```go
az := authz.MustNew(Perms, Roles)               // see authorization.md
id, err := identity.New(cfg.Identity,           // nitro.ConfigOf reads IDENTITY_*
    identity.WithStore(sqlstore.New(db)),       // default: memory
    identity.WithAuthorizer(az),
    identity.WithHooks(identity.Hooks{OnRegister: createProfile}),
)
if err := sqlstore.Migrate(ctx, db); err != nil { … } // auth_* tables

id.Mount(app, "/auth")                          // the routes below
id.MountAdmin(app, "/admin", "users.manage")    // optional
app.SetDefaultResourceMiddleware(id.Middleware()) // every Resource needs a session
```

- `id.Middleware()` accepts the session cookie or `Authorization: Bearer`. It fills `c.Claims()` (so
  `c.UserID()`, `nitro.RequireRole` and `authz` work) and `identity.PrincipalFrom(c)`.
- `Resource` with `Public: true` skips the default middleware.
- Other services verify access tokens with `identity.NewVerifier` and the JWKS at `/.well-known/jwks.json`
  (EdDSA, the default).

## Configuration

Every zero value is the secure default: `identity.Config{Secret: s}` is a complete production configuration.

| Variable | Default | Meaning |
|----------|---------|---------|
| `IDENTITY_SECRET` | — (required, ≥ 32 bytes) | Master secret: signing key, token hashes, TOTP sealing. Changing it signs everyone out and invalidates TOTP secrets, unless the old one goes to `IDENTITY_PREVIOUS_SECRETS`. |
| `IDENTITY_PREVIOUS_SECRETS` | — | Secrets that `IDENTITY_SECRET` replaced: still accepted, never used for anything new. To rotate: put the old secret here, call `id.ResealMFA(ctx, accountID)` for every account, wait for `IDENTITY_ACCESS_TTL`, then remove it. Recovery codes made under a removed secret stop working. |
| `IDENTITY_APP_URL` | — | Front-end URL, base of the e-mail links. |
| `IDENTITY_APP_NAME` | issuer | Product name in e-mails and authenticator apps. |
| `IDENTITY_ISSUER` / `IDENTITY_AUDIENCE` | `nitro-identity` | JWT `iss` / `aud`. |
| `IDENTITY_SIGNING_ALG` | `EdDSA` | Or `HS256` for a single service. |
| `IDENTITY_ACCESS_TTL` | `15m` | Bearer access token lifetime. |
| `IDENTITY_SESSION_IDLE` / `_ABSOLUTE` | `168h` / `720h` | Session limits (`IDENTITY_REMEMBER_*`: `720h` / `2160h` with "remember me"). |
| `IDENTITY_SUDO_TTL` | `10m` | How long a password confirmation unlocks sensitive actions. |
| `IDENTITY_SKIP_EMAIL_VERIFICATION` | `false` | Let unverified accounts sign in (internal apps). |
| `IDENTITY_TRUSTED_ORIGINS` | — | Origins allowed to write with the cookie (SPA on another subdomain). |
| `IDENTITY_NATIVE_REDIRECTS` | — | Native app landings for token-mode OAuth (RFC 8252): `com.example.app:/oauth`, `http://127.0.0.1` (desktop, any port). |
| `IDENTITY_IP_RATE_LIMIT` | `30` per `1m` | Requests per IP to the public routes. |
| `IDENTITY_LOGIN_MAX_FAILURES` | `10` per `15m` | Wrong passwords per account before `429`. |
| `IDENTITY_MFA_MAX_FAILURES` | `5` | Wrong codes per account per login window. |
| `IDENTITY_MFA_REQUIRED_ROLES` | — | Roles that only count after a second factor. |
| `IDENTITY_PASSWORD_MIN` / `_MAX` | `12` / `128` | Length in characters; common passwords are refused. |
| `IDENTITY_HIBP` | `false` | Refuse passwords found in Have I Been Pwned (k-anonymity: only 5 hex characters of the SHA-1 leave the server; fails open). `identity.HIBP(…)` for options. |
| `IDENTITY_EMAIL_LOGIN` | `false` | Passwordless sign-in by e-mail (link or 6-digit code, valid `IDENTITY_EMAIL_LOGIN_TTL` = `15m`). |
| `IDENTITY_OAUTH_DISABLE_SIGNUP` | `false` | OAuth sign-in only for existing accounts (`WithOAuth`). |
| `IDENTITY_AUDIT` | `false` | Store every event and serve `GET /auth/me/activity`. |
| `IDENTITY_LOCALE` | `en` | E-mail language: `en` or `pt-BR`. |
| `SMTP_URL`, `SMTP_FROM` | — | `smtp://user:pass@host:587` (STARTTLS) or `smtps://…:465`. Without it, e-mails go to the log. |
| `IDENTITY_DEVELOPMENT` | from `NITRO_ENV` | Cookie without `Secure`/`__Host-` for `http://localhost`. |

## Routes

Public routes are limited per IP. Authenticated routes accept the cookie or a bearer token; cookie writes must
come from the same origin (or `TrustedOrigins`).

| Route | Body | Answer |
|-------|------|--------|
| `POST /register` | `email`, `password`, `name` | `202` always (no account enumeration) |
| `POST /verify-email` · `/verify-email/resend` | `token` · `email` | `200` · `202` |
| `POST /login` | `email`, `password`, `remember`, `mode` (`cookie`/`token`) | `200` credentials, or `401 MFA_REQUIRED` with a `challenge` |
| `POST /login/mfa` | `challenge`, `code` (TOTP or recovery code) | `200` credentials |
| `POST /login/email` · `/login/email/verify` | `email` · `token` or `email` + `code`, `remember`, `mode` | `202` always · `200` credentials or `401 MFA_REQUIRED` (`IDENTITY_EMAIL_LOGIN`) |
| `POST /refresh` | `refresh_token` | `200` new pair (rotation) |
| `POST /logout` · `/logout-all` | — · `keep_current` | `204` · `{"revoked": n}` |
| `POST /password/forgot` · `/password/reset` | `email` · `token`, `password` | `202` · `200` (signs out every session) |
| `POST /password/change` | `current_password`, `new_password` | `200` new credentials (every other session ends) |
| `POST /confirm-password` | `password` | `200` with `sudo_until` |
| `POST /email/change` · `/email/confirm` | `email` (sudo) · `token` | `202` · `200` |
| `GET` · `PATCH` · `DELETE /me` | — · `name` · `email` (sudo, confirms the address) | account, session, roles, `permissions` |
| `GET /me/activity` | `?limit=` | recent events (`IDENTITY_AUDIT`) |
| `GET /sessions` · `DELETE /sessions/:id` | — | device list · revoke one |
| `POST /tenant` | `tenant_id` | switch the active tenant ([authorization.md](authorization.md)) |
| `GET /mfa` | — | `totp`, `enabled_at`, `recovery_codes_left` |
| `POST /mfa/totp` · `/mfa/totp/confirm` | — (sudo) · `setup_token`, `code` | secret + `otpauth://` URI · 10 recovery codes |
| `DELETE /mfa/totp` · `POST /mfa/recovery-codes` | `code` (sudo) | TOTP off · new recovery codes |
| `GET /oauth/:provider` · `/oauth/:provider/callback` (`POST` for form_post providers: Apple) | `?redirect=`, `mode`, `remember`, `code_challenge` · provider's `code`, `state` | `302` to the provider · `303` to the app (`WithOAuth`) |
| `POST /oauth/exchange` | `login_code`, `code_verifier` | `200` credentials (token mode) |
| `POST /oauth/:provider/link` · `GET /identities` · `DELETE /identities/:id` | `redirect` (sudo) · — · — (sudo) | `{"url"}` · linked providers · `204` |
| `POST /login/passkey/begin` · `/login/passkey/finish` | — · `ceremony`, `credential`, `remember`, `mode` | `{"ceremony", "options"}` · `200` credentials (`WithPasskeys`) |
| `GET /passkeys` · `POST /passkeys/begin` · `POST /passkeys` · `DELETE /passkeys/:id` | — · — (sudo) · `ceremony`, `credential`, `name` · — (sudo) | passkeys · `{"ceremony", "options"}` · `201` · `204` |
| `POST /orgs` · `GET /orgs` · `GET`/`PATCH /orgs/:org` | `name` | organization · mine · one (`WithOrganizations`) |
| `GET /orgs/:org/members` · `DELETE /orgs/:org/members/:account` | — | members with roles · remove (or leave) |
| `POST /orgs/:org/members/:account/roles` · `DELETE …/roles/:role` | `role` (sudo to add) | `204` |
| `GET`/`POST /orgs/:org/invitations` · `DELETE …/invitations/:id` | `email`, `role` (sudo) | pending · `201` · `204` |
| `GET`/`POST /orgs/:org/api-keys` · `DELETE …/api-keys/:id` | `name`, `permissions`, `expires_at` (sudo) | keys · `201` with `secret` (once) · `204` |
| `POST /invitations/info` · `/invitations/register` · `/invitations/accept` | `token` · `token`, `name`, `password` · `token` | org, e-mail, role · `201` account · `200` org |
| `GET /.well-known/jwks.json` | — | public keys (EdDSA) |

Credentials: `{"account", "session"}` plus, in token mode, `access_token`, `refresh_token`, `token_type`,
`expires_in`. In cookie mode the session goes in an `HttpOnly`, `SameSite=Lax`, `__Host-` cookie. Without `mode`,
browsers (they send `Sec-Fetch-Site`) get the cookie and other clients the tokens.

Errors use the framework's JSON error with a `code`: `INVALID_CREDENTIALS`, `EMAIL_NOT_VERIFIED`,
`TOO_MANY_ATTEMPTS` (with `Retry-After`), `TOKEN_INVALID`, `WEAK_PASSWORD`, `REAUTH_REQUIRED`, `SESSION_REVOKED`,
`UNAUTHENTICATED`, `CROSS_ORIGIN_REJECTED`, `MFA_REQUIRED`, `MFA_INVALID_CODE`, `MFA_ALREADY_ENABLED`,
`MFA_NOT_ENABLED`, `EMAIL_TAKEN`, `INVALID_INPUT`, `LAST_SIGN_IN_METHOD`, `PASSKEY_INVALID`, `PASSKEY_EXISTS`,
`PASSKEY_LIMIT`, `LAST_OWNER`, `ALREADY_MEMBER`, `INVITATION_EMAIL_MISMATCH`, `INVITATION_LIMIT`, `API_KEY_LIMIT`,
`SESSION_REQUIRED`.

## Sessions

- One table for both kinds: the device list, logout and revocation work the same for cookies and tokens.
- Refresh tokens rotate on every use. Presenting an old one after `IDENTITY_REFRESH_REUSE_GRACE` (10 s) revokes
  the session (`refresh_reused` event): a stolen token stops working for everyone.
- A revoked session stops a bearer token within `IDENTITY_SESSION_CACHE_TTL` (15 s) in other replicas, at once in
  the replica that revoked it.
- Sensitive actions (e-mail change, account deletion, MFA) need a password confirmed in the last
  `IDENTITY_SUDO_TTL`, or a fresh login: otherwise `403 REAUTH_REQUIRED`.
- `InviteFor(ctx, orgID, invitedBy, in, meta)`, `RevokeInvitationFor(ctx, orgID, invitationID)`,
  `SetMemberRoleFor(ctx, orgID, accountID, role, meta)` and `RemoveMemberFor(ctx, orgID, accountID, by, meta)` change
  membership on the application's authority: no session, permission, sudo or role-coverage check (the app made its
  own), but the same membership, invitation-cap and last-owner rules as `Invite`, `RevokeInvitation` and
  `RemoveMember`.
- `ListOrgs(ctx, after, limit)` pages through every live organization, for a platform administrator's console (it does
  not check the caller).
- `VerifyCredentials(ctx, email, password, meta)` proves an account's password without a session (same limiter as
  login), for app flows that link an existing account, such as a sign-up that finds the e-mail taken.
- `EndTenantSessions(ctx, tenantID, accountID, reason)` ends the sessions whose active tenant is `tenantID`: all of
  them (a suspended or deleted tenant) or one account's (its access there was removed); its sessions in other tenants
  stay. Needs a store with `TenantSessionStore` (memory and `sqlstore` have it).
- Password reset, disabling an account and refresh reuse end every session. A password change ends them too and
  gives the current device a new one; turning MFA on or off ends the other sessions.

## Sign-in by e-mail

With `IDENTITY_EMAIL_LOGIN=true`, `POST /auth/login/email {"email"}` always answers `202` and, for an active
account, sends one e-mail with a link (`{AppURL}/login/email?token=…`, 256-bit token) and a 6-digit code for the
same challenge, valid 15 minutes. The front end sends `POST /auth/login/email/verify` with `{"token"}` from the
link, or `{"email", "code"}` when the user types the code.

- Link and code work once; redeeming one voids the other, and a new e-mail voids the previous pair.
- Five wrong codes for an address void the code (`429` until a new e-mail); unknown addresses count the same way.
- The session's `amr` is `["email"]`. With MFA on, the answer is `401 MFA_REQUIRED` and `/login/mfa` finishes
  with `["email","otp"]`.
- Redeeming it for an unverified account verifies the address and **removes the password** typed at
  registration: nobody had proved that address, so it may be an attacker's (account pre-hijacking). The owner sets
  a password with `/password/forgot`.

## Social sign-in (OAuth2/OIDC)

```go
id, _ := identity.New(cfg.Identity, identity.WithOAuth(
    nitro.GoogleOAuth(nitro.OAuthConfig{ClientID: …, ClientSecret: …, RedirectURL: "https://api.example.com/auth/oauth/google/callback"}),
    nitro.GitHubOAuth(…),
    nitro.MicrosoftOAuth(…), // Entra ID and personal accounts ("common" tenant)
    apple,                   // apple, err := nitro.AppleOAuth(nitro.AppleOAuthConfig{…})
    // or nitro.NewOAuthProvider for any provider with a user-info endpoint
))
```

| Provider | Notes |
|----------|-------|
| Google | OIDC user info; `verified_email` decides the link by e-mail. PKCE. |
| GitHub | `user:email`; the public or primary verified address. PKCE. |
| Microsoft | The user comes from the ID token, checked against Microsoft's JWKS (RS256), client id, expiry and issuer `login.microsoftonline.com/{tid}/v2.0`. Entra lets directory admins set any e-mail on a user, so it counts as verified only for personal accounts or with the optional claim `xms_edov` (add it in the app registration); otherwise the account must be linked from a signed-in session (the "nOAuth" takeover is closed). For one directory set `Endpoints.AuthURL`/`TokenURL` to `…/{tenant}/oauth2/v2.0/…`. PKCE. |
| Apple | `nitro.AppleOAuthConfig{ClientID: <Services ID>, TeamID, KeyID, PrivateKey: <.p8 PEM>, RedirectURL}`. Apple POSTs the callback (`response_mode=form_post`): identity serves `POST /auth/oauth/apple/callback` and sends that provider's state cookie with `SameSite=None; Secure`. The client secret is an ES256 JWT made per exchange; the ID token is checked against Apple's JWKS. Apple verifies every address, private relay ones included. HTTPS only (no local http callback). |

1. A sign-in button links to `GET /auth/oauth/google?redirect=/dashboard`. The answer sets a short HttpOnly
   cookie with the `state` and the PKCE verifier (sealed) and redirects to the provider.
2. The provider calls `/auth/oauth/google/callback`. Without the cookie of the browser that started (login CSRF),
   with another `state` or after 10 minutes, it ends at `{AppURL}/login?error=oauth_state`.
3. Account: a provider user seen before signs in its account. Otherwise the provider must say the e-mail is
   verified (`?error=email_not_verified` if not): the account with that address is linked (an unverified one is
   verified and loses its unproven password), or a new one is created (`IDENTITY_OAUTH_DISABLE_SIGNUP` turns this
   off). Every link sends the owner an e-mail.
4. Cookie mode sets the session and redirects to `redirect`. Token mode (`?mode=token&code_challenge=…`, for
   SPAs on another origin and mobile apps) redirects to `redirect#login_code=…`; the client sends
   `POST /auth/oauth/exchange {"login_code", "code_verifier"}` within 2 minutes. With MFA on, the landing URL has
   `#mfa_challenge=…` for `POST /auth/login/mfa`. Secrets go after `#`, so they reach no server log or `Referer`.

**Native apps** (iOS, Android, desktop) open `GET /auth/oauth/{provider}?mode=token&code_challenge=…&redirect=…` in
the system browser (`ASWebAuthenticationSession`, Custom Tabs) and land on a Universal/App Link (an HTTPS URL of the
app's origin) or on an entry of `IDENTITY_NATIVE_REDIRECTS` (`com.example.app:/oauth`, or `http://127.0.0.1` with any
port); then `POST /auth/oauth/exchange` with the verifier. E-mail and password, MFA, passkeys and refresh
(`mode: "token"`) work the same way, and every session shows in `GET /auth/sessions` for the user to revoke.

`redirect` is a path of `IDENTITY_APP_URL` or a URL of its origin or of `IDENTITY_TRUSTED_ORIGINS` (or, in token mode, a native redirect); anything else
is `422`. Errors land on `redirect?error=` (`oauth_denied`, `oauth_failed`, `email_not_verified`,
`account_disabled`, `identity_in_use`, `signup_disabled`). The session's `amr` is `["fed"]`.

Signed-in users link more providers with `POST /auth/oauth/github/link {"redirect"}` (sudo; answers the URL to
open) and remove them with `DELETE /auth/identities/:id` (sudo). An account without a password keeps its last
link or passkey (`409 LAST_SIGN_IN_METHOD`) unless e-mail sign-in is on. Linked identities live in
`auth_identities` (migration `00002`).

## Passkeys (WebAuthn)

The `identity/passkey` submodule runs the WebAuthn ceremonies with
[go-webauthn](https://github.com/go-webauthn/webauthn), outside the core's `go.mod`:

```go
import "github.com/rodrigocelsius/go-nitro/modules/identity/passkey/v3"

pk := passkey.MustNew(passkey.FromIdentity(cfg.Identity)) // RP ID = host of IDENTITY_APP_URL
id, _ := identity.New(cfg.Identity, identity.WithPasskeys(pk))
```

`FromIdentity` takes the RP ID from the host of `IDENTITY_APP_URL` and the allowed origins from it plus
`IDENTITY_TRUSTED_ORIGINS`; fill `passkey.Config` yourself to use a parent domain (`example.com` serves
`app.example.com` too). Passkeys never move to another RP ID, so choose it once.

Adding a passkey (signed in, sudo):

```js
let r = await post("/auth/passkeys/begin")
const cred = await navigator.credentials.create({publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(r.options.publicKey)})
await post("/auth/passkeys", {ceremony: r.ceremony, credential: cred.toJSON(), name: "My laptop"})
```

Signing in (no e-mail field; the browser offers the passkeys it holds for the site):

```js
r = await post("/auth/login/passkey/begin")
const a = await navigator.credentials.get({publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(r.options.publicKey)})
await post("/auth/login/passkey/finish", {ceremony: r.ceremony, credential: a.toJSON()})
```

- Passkeys are discoverable credentials with user verification required (biometrics or PIN) and no
  attestation. The session's `amr` is `["hwk"]`, which counts as two factors: no TOTP step follows and roles
  that require MFA apply.
- Each ceremony is stored server side (`auth_challenges`), lasts 5 minutes and is used once, whatever the
  outcome; a registration ceremony only finishes in the session that began it.
- The browser binds every response to the origin and the RP ID, so a phishing site cannot use it. A signature
  counter that does not grow (a cloned security key) refuses the sign-in (`login_failed`,
  `passkey_clone_warning`). Synced passkeys keep a zero counter.
- Up to 20 passkeys per account; each one added sends the owner an e-mail (`passkey_added`). Removal needs sudo
  and keeps the last way to sign in. Passkeys live in `auth_passkeys` (migration `00003`).

## Organizations and API keys

```go
perms := authz.Define(append(identity.OrgResources(), authz.Resource("posts", "read", "write"))...)
az := authz.MustNew(perms, authz.Roles{
    "owner":  {"orgs.*", "members.*", "api_keys.*", "posts.*"},
    "admin":  {"members.manage", "posts.*"},
    "member": {"posts.read"},
})
id, _ := identity.New(cfg.Identity, identity.WithAuthorizer(az), identity.WithOrganizations("owner"))
```

An organization is a tenant: its id is the `tenant_id` of its members' roles, so `POST /auth/tenant`, `authz`
checks and `c.TenantID()` work as in [authorization.md](authorization.md). `New` fails unless the owner role
grants `orgs.manage`, `members.manage` and `api_keys.manage`.

- **Create:** any signed-in account (10 per hour) creates one and becomes its owner. Members list it at
  `GET /auth/orgs`; others get `404` for its id.
- **Invite:** `members.manage` sends `{email, role}`; the e-mail carries `{AppURL}/invitations/accept?token=…`
  (single use, 7 days, `IDENTITY_INVITATION_TTL`; a new invitation to the address replaces the old one). The page
  shows `POST /auth/invitations/info`, then either `POST /auth/invitations/accept` (signed in with the invited,
  verified address) or `POST /auth/invitations/register {token, name, password}` (creates the account, verified,
  and joins).
- **Roles:** nobody hands out a role with permissions they lack, or removes a member who holds more. The last owner
  cannot leave, lose the role or delete the account (`409 LAST_OWNER`).
- **API keys:** `api_keys.manage` plus sudo mints `nk_…` keys holding some of the caller's permissions
  (`posts.read`, `posts.*`; never `*`), optionally expiring. The secret is shown once; only its SHA-256 and last 4
  characters are kept. `id.Middleware()` accepts `Authorization: Bearer nk_…`: the request gets the organization
  as tenant, `identity.PrincipalFrom(c).APIKeyID`, no user id and an `authz` subject with exactly the key's
  permissions. Account routes answer `403 SESSION_REQUIRED` to keys. Revocation reaches other replicas within
  `IDENTITY_SESSION_CACHE_TTL`; `last_used_at` is written at most once a minute.
- **Key prefix and imported keys:** `Config.APIKeyPrefix` (`IDENTITY_API_KEY_PREFIX`, e.g. `ak_`) replaces `nk_` in
  the keys you issue. To keep keys imported from another system working, store them with the SHA-256 (hex) of the
  whole key and set `Config.LegacyAPIKey` to a shape check of the old format (`ak_` + 48 hex digits, say): such
  bearers are then looked up like the keys issued here.

- **Slugs:** every organization has a unique slug for URLs (`acme`), derived from the name on create (a random
  suffix when taken) or given as `{name, slug}`; `PATCH /auth/orgs/:org {slug}` changes it (`409 SLUG_TAKEN`).
  `id.OrgBySlug(ctx, p, slug)` resolves it for a member; `id.LookupOrg(ctx, idOrSlug)` for internal callers.
- **Delete and restore:** `DELETE /auth/orgs/:org` (`orgs.manage` plus sudo) removes the members' roles at once,
  and its API keys and invitations stop working. Its owners list it at `GET /auth/orgs/deleted` (with
  `restore_until`) and bring it back, members included, with `POST /auth/orgs/:org/restore` (sudo) within
  `IDENTITY_ORG_RESTORE_WINDOW` (7 days); run `id.PurgeDeletedOrgs(ctx)` periodically to remove the expired ones
  for good. Events `org_deleted`, `org_restored`, `org_purged`.

Tables `auth_orgs`, `auth_invitations` and `auth_api_keys` (migrations `00004` and `00006`); members are rows of
`auth_role_assignments`.

### Delegated sessions (for extensions)

`identity.WithScopes(map[string]identity.Scope{"read": {Role: "reader", Requires: "posts.read"}})` declares what an
account may delegate to an OAuth client in one organization. `id.IssueSession(ctx, accountID,
identity.SessionInput{Kind, TenantID, ClientID, Scopes, AMR}, meta)` starts a session for an account an extension
authenticated (OAuth server, device authorization, SSO). A delegated session acts only with its scopes' roles,
keeps them only while the account still holds each scope's `Requires` permission in that organization (global roles
never count), cannot switch tenants and cannot manage the organization. Access tokens carry `client_id` and `scope`
(RFC 9068); `Principal.ClientID`/`Scopes` expose them.

## OAuth server and device sign-in (`identity/oauthserver`)

Lets third-party clients (AI agents, editors, integrations) act on one organization on a person's behalf, and the
app's own CLI sign in with a code typed in the browser.

```go
id, _ := identity.New(cfg, identity.WithAuthorizer(az), identity.WithOrganizations("owner"),
    identity.WithScopes(map[string]identity.Scope{
        "read":  {Role: "reader", Requires: "posts.read", Description: "Read your posts"},
        "write": {Role: "writer", Requires: "posts.write", Description: "Change your posts"},
    }))
srv, _ := oauthserver.New(id, oauthserver.Config{Issuer: "https://api.example.com"},
    oauthserver.WithStore(store.OAuth()), // identity/sqlstore; migration 00007
    oauthserver.WithClients(oauthserver.Client{ID: "example-cli", Name: "Example CLI", FirstParty: true}))
srv.Mount(app, "/oauth")
```

- **Clients** register themselves (RFC 7591, `POST /oauth/register`, throttled per IP and globally) as public clients:
  authorization code with PKCE S256 only; redirect URIs are https, loopback http (any port, RFC 8252) or a
  native app scheme. Metadata at `/.well-known/oauth-authorization-server` (RFC 8414).
- **Consent:** `GET /oauth/authorize` validates and redirects to the app's page (`OAUTH_CONSENT_PATH`, default
  `/oauth/consent`); an unknown client or redirect URI is never redirected to. The page reads `GET /oauth/consent`
  (client, scopes, the person's organizations with the scopes they may grant) and posts the answer to
  `POST /oauth/consent` (`tenant_id`, `approve`), then sends the browser to `redirect_to`.
- **Grants are sessions:** the code exchange (`POST /oauth/token`, form) issues an identity session delegated to
  the client (`identity.IssueSession`): identity's access JWT with `client_id` and `scope`, a rotating refresh
  token with reuse detection, `OAUTH_GRANT_IDLE` (30 days) and `OAUTH_GRANT_ABSOLUTE` (365 days). It acts with the
  scopes' roles in that organization only while the person may still grant them. `POST /oauth/revoke` (RFC 7009);
  the person lists and revokes grants at `GET`/`DELETE /oauth/grants`.
- **Device sign-in** (RFC 8628): `POST /oauth/device_authorization` returns a device code and a user code like
  `WDJB-MJHT`; the person opens `{AppURL}/device` (`OAUTH_DEVICE_PATH`), which reads `GET /oauth/device?user_code=`
  and answers `POST /oauth/device`; the device polls `POST /oauth/token` with
  `grant_type=urn:ietf:params:oauth:grant-type:device_code` (`authorization_pending`, `slow_down`,
  `access_denied`, `expired_token`). First-party clients get the person's own session, with the second factor
  of the session that approved; third-party ones a delegated session for the organization picked.
- Run `srv.Cleanup(ctx)` periodically to drop expired codes.

## Directory provisioning (`identity/scim`)

The company's identity provider (Okta, Entra ID, JumpCloud, Google) manages an organization's members through
SCIM 2.0 (RFC 7643/7644):

```go
svc, _ := scim.New(id, scim.WithStore(store.Scim()), // identity/sqlstore; migration 00008
    scim.WithRoles("admin", "developer", "viewer"))  // what provisioning may give, most privileged first
svc.MountSettings(app, "/auth")                     // administrators: /auth/orgs/:org/scim
svc.Mount(app, "/scim/v2", "https://api.example.com/scim/v2")
```

- An administrator (`members.manage`; sudo and every permission of the roles to configure it or issue a token)
  sets the default role and maps group names to roles (`PUT /auth/orgs/:org/scim`), then gets the bearer token
  (`POST /auth/orgs/:org/scim/token`, shown once; the old one stops working). `DELETE` turns it off and forgets
  the directory; members stay.
- The provider calls `/Users` and `/Groups` (list with `filter=userName eq "x"`, `externalId`, `displayName`, `id`;
  paging; create, replace, PATCH with Entra's string booleans and Okta's path-less operations; delete), plus
  `/ServiceProviderConfig`, `/ResourceTypes` and `/Schemas`. Failed tokens are throttled per IP.
- Effects: an active user is invited with the role of its most privileged mapped group (or the default role) and
  joins by accepting; a member's role follows its groups; a deactivated or deleted user leaves; owners and members
  added by hand are never touched. `userName` is the e-mail, or the primary e-mail when it is not an address.
- The same effects are available to other extensions: `Identity.ProvisionMember`, `DeprovisionMember`,
  `OrgAccess`, `MayGrant`.

## Enterprise single sign-on (`identity/sso`, `identity/saml`)

An organization signs its people in through its own identity provider (Okta, Entra ID, Google Workspace) with
SAML 2.0. `identity/sso` holds the rules and endpoints; the protocol is the separate module `identity/saml`
(gosaml2), so apps without SAML do not carry its XML dependencies.

```go
svc, _ := sso.New(id, saml.Protocol{}, sso.Config{BaseURL: "https://api.example.com/sso", RecordPrefix: "example"},
    sso.WithStore(store.SSO()),            // identity/sqlstore; migration 00009
    sso.WithRoles("developer", "viewer"))  // roles a connection may give newcomers
svc.MountSettings(app, "/auth")             // administrators: /auth/orgs/:org/sso
svc.Mount(app, "/sso")                      // discover, start, metadata, acs
```

- **Setup** (`orgs.manage`; sudo and the default role grantable to change it): the provider's entity id, https sign-in
  URL and certificate, the e-mail domains and the default role; the response says what to set at the provider
  (entity id, ACS URL, metadata URL). `idp_metadata` (the provider's XML) replaces the three `idp_*` fields;
  `idp_certificate` takes several PEM blocks while the provider rotates its key. Each domain is proved by a TXT record
  `_<prefix>-sso.<domain>` = `<prefix>-sso=<token>` (`POST …/sso/verify`); one organization holds a domain verified.
- **Sign-in:** the login page asks `POST /sso/discover {email}`, then sends the browser to
  `GET /sso/start?email=` (or `?org=`), with identity's `redirect`, `mode=token&code_challenge=` and `remember`. The
  provider posts its answer to `/sso/:org/acs`: signature, issuer, audience, recipient and time are checked, the
  assertion is used once, the e-mail must be in a verified domain. The account is linked (provider `sso:<org>`) or
  created verified and joins with the default role; sessions carry AMR `sso`. Answers started at the provider
  (no RelayState) go back through `start`, so every sign-in is bound to the browser's state cookie.
- **Enforcement:** with `enforce`, accounts of the verified domains can sign in only through SSO
  (`SSO_REQUIRED` for passwords, e-mail links, passkeys and social sign-in); accounts holding a global role are
  exempt and never sign in through an organization.
- Extensions can reuse the pieces: `StartFederated`/`FinishFederated` (round trip, account linking, MFA, token
  mode), `AddSignInCheck`, `JoinOrg`.

## Data export

`GET /auth/me/export` (sudo) returns everything identity keeps about the caller (account, memberships and roles,
sessions, passkeys, linked identities, activity) as a JSON attachment, without secrets. `Hooks.OnExportAccount`
returns the app's own data about the account, added under `"app"`. With `DELETE /me` and `Hooks.OnDeleteAccount`
it covers the data subject's rights of access and deletion.

## Audit log (`identity/audit`)

```go
log := audit.New(id, store.Audit())                               // identity/sqlstore; migration 00010
app.UsePost(audit.Middleware("api", log.Sink(), nil))             // every authenticated POST/PUT/PATCH/DELETE
log.MountOrg(app, "/auth")                                        // GET /auth/orgs/:org/audit (members.manage)
log.MountAdmin(app, "/admin", "platform.audit")                   // GET /admin/audit (global role)
log.MountIngest(app, "/internal/audit", authenticateService)      // other services' batches
defer log.Close()
```

Entries hold who (account, API key or OAuth client), what (`DELETE /v1/orgs/{org}/keys/{id}` and the ids), the
status, the organization, IP, user agent and request id; never bodies. Other services record with
`audit.Middleware(name, audit.Client(url, token), actor)`. `Hooks.OnEvent` can add identity events with
`audit.FromEvent`. Reads filter by actor, service, action prefix and time, and export as CSV or NDJSON
(`?format=`). Run `log.Prune(ctx, retention)` periodically.

## MFA (TOTP)

1. `POST /auth/mfa/totp` (sudo) returns `secret`, `uri` (render it as a QR code) and `setup_token`.
2. `POST /auth/mfa/totp/confirm {"setup_token", "code"}` turns TOTP on and returns 10 recovery codes, shown once.
   Other sessions are signed out and the user gets an e-mail.
3. From then on `POST /auth/login` answers `401 MFA_REQUIRED` with `challenge` (valid 5 min); the client sends
   `POST /auth/login/mfa {"challenge", "code"}`.

A code works once, across replicas; ±30 s of clock drift is accepted. Recovery codes (`xxxxx-xxxxx`, case and
spaces ignored) are single use and alert the user by e-mail. Turning TOTP off or regenerating codes needs sudo and a
current code. The secret is stored encrypted (AES-256-GCM, bound to the account). The session's `amr` is
`["pwd","otp"]` (or `"mfa"` for a recovery code): roles in `IDENTITY_MFA_REQUIRED_ROLES` or `authz.MFARoles`
only count there, and `authz.RequireMFA()` checks it.

Moving accounts from another system keeps their authenticators: `id.ImportTOTP(ctx, accountID, secret,
enabledAt)` turns TOTP on with the base32 secret the person's app already has (no e-mail, sessions and recovery
codes kept; recovery codes hashed elsewhere cannot be imported, the person regenerates them).

## Hooks and events

```go
identity.Hooks{
    OnRegister:      func(ctx, a) error { return profiles.Create(ctx, a.ID) }, // same transaction
    OnDeleteAccount: func(ctx, a) error { return profiles.Delete(ctx, a.ID) },
    OnEventTx:       func(ctx, e identity.Event) error { return outbox.Append(ctx, e) }, // same transaction
    OnEvent:         func(ctx, e identity.Event) { metrics.Inc(string(e.Type)) }, // after commit
    TenantMember:    func(ctx, accountID, tenantID) (bool, error) { … },
}
```

Events: `registered`, `email_verified`, `login_succeeded`, `login_failed` (with `reason`), `logout`,
`logout_all`, `session_revoked`, `refresh_reused`, `password_reset`, `password_changed`, `sudo_confirmed`,
`email_change_requested`, `email_changed`, `profile_updated`, `account_deleted`, `account_disabled`,
`account_enabled`, `role_assigned`, `role_unassigned`, `tenant_switched`, `mfa_enabled`, `mfa_disabled`,
`recovery_code_used`, `recovery_codes_regenerated`, `identity_linked`, `identity_unlinked`, `passkey_added`,
`passkey_removed`, `org_created`, `org_updated`, `member_invited`, `invitation_accepted`, `member_removed`,
`api_key_created`, `api_key_revoked`, `session_issued`, `org_deleted`, `org_restored`, `org_purged`. `OnEventTx` is the
place for a transactional outbox: it runs where the event happens, inside the change's transaction (the store's
`InTx` context), so the event and the change commit together. E-mail templates (en, pt-BR) are replaced with
`identity.WithMailTemplate(locale, kind, subject, body)`.

## Production

- **Store:** `identity/sqlstore` (Postgres, SQLite; BLinq). `sqlstore.WithPrefix("acme_")` renames the tables;
  `Migrate` keeps its own version table, apart from the app's migrations.
- **Several replicas:** `identity/redislimiter` shares the limits through Redis/Valkey
  (`identity.WithLimiter(redislimiter.New(rdb))`); it falls back to memory while Redis is down.
- **Secret:** generate with `openssl rand -hex 32`, keep it in a secret manager and keep it stable.
- **Origins:** an SPA on another subdomain needs `IDENTITY_TRUSTED_ORIGINS` and CORS with credentials.
- **Account administration:** `MountAdmin`, or `id.DisableAccount`, `id.AssignRole`, … from your code. Assigning a role (`POST /admin/accounts/:id/roles`, `POST /orgs/:org/members/:account/roles`) and inviting need sudo.
- **Long-lived responses:** `id.SessionCheck(c)` captures the caller and returns a check that fails once the session ends (logout, revocation, password change, account disabled) or the API key is revoked; notify's feed stream runs it at every heartbeat (`notify.StreamCheck(id.SessionCheck)`).

## Migrating from `AuthRoutes`

`app.AuthRoutes` (register, login, refresh, logout over a `UserLookup`/`UserCreator`) keeps working; `identity`
replaces it when the app needs verification, recovery, sessions, MFA or roles that change without a new login.

| Before | After |
|---|---|
| `auth := nitro.NewAuth(cfg).WithStore(users, users)` | `id, _ := identity.New(cfg.Identity, identity.WithStore(sqlstore.New(db)))` + `sqlstore.Migrate` |
| `app.AuthRoutes("/auth", auth)` | `id.Mount(app, "/auth")` |
| `nitro.JWTMiddleware(auth.Provider())` | `id.Middleware()` — same `c.Claims()`, `c.UserID()`, `c.TenantID()`, `nitro.RequireRole` |
| other services validate the shared secret | `identity.NewVerifier` + `nitro.JWTMiddleware`, keys from `/.well-known/jwks.json` |
| `POST /register` answers tokens | `202`, then the verification link (`SkipEmailVerification` keeps the old flow) |
| `POST /login` answers tokens | `{"email", "password", "mode": "token"}` answers tokens; without `mode`, the session cookie |
| `POST /refresh`, `POST /logout` | same paths; refresh tokens rotate and a reused one revokes the session |
| `User.Roles`, `User.TenantID` | `id.AssignRole(ctx, accountID, role, tenantID)`; tenant switch with `POST /auth/tenant` |
| `User.Active = false` | `id.DisableAccount` |

Existing users are copied once with the store: keep the bcrypt hash and identity verifies it and re-hashes to
argon2id at the next sign-in, so nobody resets a password.

```go
for _, u := range oldUsers {
    now := time.Now()
    a := &identity.Account{ID: u.ID, Email: identity.NormalizeEmail(u.Email), Name: u.Name, PasswordHash: u.PasswordHash,
        Status: identity.StatusActive, EmailVerifiedAt: &now, CreatedAt: u.CreatedAt, UpdatedAt: now}
    if !u.Active { a.Status = identity.StatusDisabled }
    if err := store.CreateAccount(ctx, a); err != nil { … }
    for _, r := range u.Roles { _ = store.AssignRole(ctx, a.ID, r, u.TenantID) }
}
```

`sqlstore` ids are UUIDs: keep the old id when it is one (foreign keys in your tables keep working), or map
integer ids to new UUIDs. Mark addresses verified only when the old system verified them. Tokens issued by
`AuthRoutes` are not accepted by `id.Middleware()`: clients sign in once after the switch (or run both
middlewares side by side during the transition).

## Tests

```go
k := identitytest.New(t, identity.Config{SkipEmailVerification: true}) // memory, fake clock and mailer
app := nitro.New(); k.ID.Mount(app, "/auth")
c := identitytest.NewClient(t, identitytest.Serve(t, app))
r := c.Do("POST", "/auth/login", map[string]any{"email": e, "password": pw, "mode": "token"})
k.Clock.Advance(16 * time.Minute)               // expire the access token
link := k.Mailer.Token(e, identity.MailVerifyEmail)
code := identitytest.TOTPCode(t, secret, k.Clock.Now())
```

`identitytest.StoreSuite(t, newStore)` checks a custom `identity.Store` against the contract.

## Security checklist (OWASP ASVS 5.0)

Each item lists the test that covers it (`identity/` unless noted), grouped by the ASVS chapters V6
(Authentication), V7 (Session management) and V8 (Authorization).

| ASVS | Requirement | Covered by |
|------|-------------|------------|
| V6 | Passwords of at least 12 characters, up to 128, any character; common and context passwords refused | `TestPasswordPolicy`, `TestRegisterValidation` |
| V6 | Passwords stored with argon2id; legacy bcrypt verified and upgraded | `TestArgon2idHashVerify`, `TestLegacyBcryptVerifiesAndNeedsRehash`, `TestLegacyHashIsUpgradedOnLogin` |
| V6 | No account enumeration on sign-up, login, recovery and resend | `TestHTTPNoEnumeration`, `TestRegisterExistingIsUniform`, `TestLoginFailuresAreUniformAndThrottled` |
| V6 | Brute force throttled per account and per IP, with `Retry-After`, no permanent lockout | `TestLoginFailuresAreUniformAndThrottled`, `TestHTTPRateLimitRetryAfter`, `TestHTTPAccountThrottleRetryAfter`, `redislimiter: TestLoginLockout` |
| V6 | Recovery tokens random, single use, short lived, hashed at rest; reset ends every session | `TestForgotAndResetPassword`, `TestHTTPRecoveryFlows`, `TestTokensAndSessionTokens` |
| V6 | E-mail cap per address for verification and reset messages | `TestMailCapPerAddress` |
| V6 | Users are notified of password, e-mail and MFA changes | `TestChangePassword`, `TestSudoAndEmailChange`, `TestMFAFlow` |
| V6 | TOTP per RFC 6238, single use (also concurrently), ±1 step, throttled | `otp: TestRFC6238Vectors`, `TestVerifyWindowAndReplay`; `TestMFAFlow`, `TestMFAConcurrentCode`, `TestMFABruteForceAndDrift` |
| V6 | MFA secrets encrypted and bound to the account; recovery codes hashed and single use | `TestSealBindsAccountAndPurpose`, `TestMFAChallengeIntegrity`, `TestMFAFlow`, `sqlstore: TestMFAOnPostgres` |
| V6 | Phishing-resistant passkeys: origin and RP ID bound, user verification, single-use ceremonies, clone detection | `passkey: TestSignInAttacks`, `TestRegistrationAttacks`, `TestCounterDetectsClones`; `TestPasskeyCeremonies`, `TestPasskeyRegistrationBinding` |
| V6 | Re-authentication before sensitive actions | `TestHTTPSudoAndSessions`, `TestSudoAndEmailChange`, `TestPasswordConfirmThrottle` |
| V7 | Session tokens random, hashed at rest; cookie `HttpOnly`, `Secure`, `SameSite`, `__Host-` | `TestTokensAndSessionTokens`, `TestHTTPProductionCookieAttributes` |
| V7 | Idle and absolute timeouts; logout and logout everywhere | `TestSessionTimeouts`, `TestLogoutAndLogoutAll` |
| V7 | Users list and revoke their sessions; revocation reaches bearer tokens | `TestSessionsListAndRevoke`, `TestHTTPTokenFlow` |
| V7 | Refresh token rotation with reuse detection, one winner under concurrency | `TestRefreshRotationAndReuse`, `TestConcurrentRefreshHasOneWinner` |
| V7 | Sessions end on password reset, account disable and MFA changes | `TestForgotAndResetPassword`, `TestDisableRevokesSessions`, `TestMFAFlow` |
| V7 | Cross-site requests cannot sign in or write with the cookie (also after MFA) | `TestHTTPCrossOriginProtection`, `TestMFACookieLoginIsSameOrigin` |
| V8 | Deny by default; undeclared permissions fail at boot or closed | `authz: TestBootValidation`, `TestNotInstalledFailsClosed` |
| V8 | Per-record policies (ownership) on routes and Resources | `authz: TestPolicies`, `TestResourceGuard`; `examples/modules/identity` |
| V8 | Tenant isolation; roles per tenant; tenant admins confined | `TestTenantRolesAndSwitch`, `TestTenantIsolationOnResource`, `TestMountAdmin` |
| V8 | Role changes reach live tokens; no privilege escalation by admins | `TestRoleChangesReachLiveTokens`, `authz: TestCoversPreventsEscalation` |
| V8 | Organizations: members only see their own; no escalation through invitations, roles or API keys; the last owner stays | `TestOrgLifecycle`, `TestInvitationEdges`, `TestAPIKeys` |
| V8 | API keys: random, hashed, scoped to declared permissions, revocable, expiring, refused on account routes | `TestAPIKeys`, `TestOrgsHTTP` |
| V8 | Sensitive roles require MFA | `TestMFARoles`, `TestMFARequiredRoles`, `authz: TestBypassAndMFA` |
| V8 | Every route of an app with the four modules × role × tenant × anonymous × API key matches its policy; other tenants' ids are 404 | `examples/apps/saas: TestAuthorizationMatrix` |
| V8 | Granting a role and inviting need sudo | `TestRoleGrantsNeedSudo`; `examples/apps/saas: TestSudo` |
| V8 | The last owner stays under concurrent removals | `sqlstore: TestRaceLastOwner` (memory, SQLite, Postgres) |
| V7 | Long-lived responses (notify's feed stream) end with their session or API key | `TestSessionCheck`; `examples/apps/saas: TestDisabledAccountLosesFeedAndStream` |
| V6/V7 | One-time secrets win once under 16 concurrent callers on Postgres: refresh, TOTP, recovery codes, sign-in and reset links | `sqlstore: TestRaceRefreshRotation`, `TestRaceMFACodes`, `TestRaceEmailLinks` |
