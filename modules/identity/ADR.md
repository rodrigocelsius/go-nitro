# ADR — `identity` module

- Status: accepted (2026-12-05)

## Context

go-nitro ships authentication primitives (`nitro.NewAuth` + `AuthRoutes`, JWT, sessions, OAuth2/OIDC, BFF,
`RequireRole`) but no complete account lifecycle: e-mail verification, password reset and change, e-mail
change, MFA, per-device sessions, re-authentication, SQL persistence, permissions or record-level policies.
Every app re-implements these, and the hardened reference (pgharbor `modules/auth`) is app-specific.

## Decisions

1. **Separate module.** `github.com/rodrigocelsius/go-nitro/modules/identity/v3`, versioned and released with the
   rest of the repository. No refactoring of `pkg/`, `domain/` or `usecases/`; `nitro.NewAuth` +
   `AuthRoutes` stay as the minimal path. Heavy dependencies (pgx, go-redis, go-webauthn, casbin) live in
   submodules (`sqlstore`, `redislimiter`, `passkey`, `authz/casbinauthz`).
2. **The module owns the `auth_*` tables.** The app keeps its profile in its own table and links it in
   `Hooks.OnRegister`, inside the registration transaction. The table prefix is configurable.
3. **One session model, two transports.** Every login creates a row in `auth_sessions` (`sid`).
   Browsers get an opaque `__Host-` cookie (256-bit secret stored as a hash); API/mobile clients get a
   15-minute access JWT carrying `sid` plus an opaque rotating refresh token with reuse detection
   (a replayed previous refresh token revokes the session). Logout revokes the row on the server; bearer
   tokens are checked against the session with a short cache. Idle + absolute timeouts apply to both.
4. **Asymmetric tokens by default.** Access JWTs are signed with EdDSA and published at
   `/.well-known/jwks.json` so other services verify without being able to mint; HS256 is allowed for
   single-service apps.
5. **argon2id** (m=19 MiB, t=2, p=1) for passwords; legacy bcrypt hashes verify and are re-hashed on the
   next successful login. Password policy follows NIST SP 800-63B-4: length (12–128), common-password
   list, optional breach check, no composition rules.
6. **Roles declared in code** (`authz.Roles`), versioned in git and validated at boot. Assignments are per
   account, global or per tenant, kept in the store; permissions are resolved server-side and cached by
   `authz_version`, so tokens carry only roles and a version. Record-level rules are typed Go policies;
   an `Authorizer` interface lets apps plug Casbin or a ReBAC engine.
7. **Secure by default.** Uniform responses against account enumeration, dummy hash on unknown e-mails,
   per-IP and per-account throttling without permanent lockout, single-use hashed tokens per purpose,
   new session id on every privilege change, `Sec-Fetch-Site`/`Origin` CSRF checks for cookie requests,
   and a 10-minute sudo window for sensitive actions.

## Consequences

- Apps get every account flow from `identity.New` + `Mount`, with memory adapters for tests and
  development and SQL/Redis adapters for production.
- Tokens issued by `AuthRoutes` are not accepted by `identity` (different issuers); migrating is opt-in.
- Out of scope at first: SCIM, SAML, acting as an OAuth server, device authorization grant.

## Amendment (2026-12-10): delegation and the OAuth server

Berth needed the OAuth server and the device grant, so they moved here from its `modules/auth`:

1. **Grants are sessions.** `WithScopes` maps scopes to roles in a tenant (each needing a permission there);
   `IssueSession` starts a session an extension authenticated, optionally delegated to a client. Refresh,
   rotation, reuse detection, revocation and the device list stay one mechanism; no opaque token table.
2. **Delegation never widens access.** A delegated session holds only its scopes' roles, only while the account
   holds each scope's permission in that tenant (global roles never count), cannot switch tenants or manage the
   organization, and refreshes only through its client (`RefreshClient`).
3. **`identity/oauthserver`** (same module, no new dependency): RFC 6749/7636/7591/7009/8414/8628 for public
   clients, its own `Store` (memory, and `sqlstore.Store.OAuth()`), consent and device pages left to the app.
4. Organizations gained slugs and a restore window (`DeleteOrg`/`RestoreOrg`/`PurgeDeletedOrgs`), also from Berth.
5. **`identity/scim`** (same module): SCIM 2.0 provisioning. Provisioning never skips consent (a new member is
   invited), never touches owners, and only gives roles from an explicit ranked list the configuring person can
   grant. Membership changes go through `ProvisionMember`/`DeprovisionMember`.
6. **`identity/sso` + module `identity/saml`**: enterprise SSO. Rules, domain proofs, storage and endpoints stay
   in this module behind a `Protocol` port; the SAML implementation (gosaml2, XML signatures) is a separate
   module. The sign-in reuses the OAuth round trip (`StartFederated`/`FinishFederated`: sealed state cookie,
   account linking, MFA, token mode), so there is one way accounts get linked or created. IdP-initiated answers
   are restarted as SP-initiated ones rather than accepted without state. Enforcement is a generic
   `AddSignInCheck` run before every session starts.
