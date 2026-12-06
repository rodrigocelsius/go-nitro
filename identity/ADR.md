# ADR — `identity` module

- Status: accepted (2026-12-05)
- Full analysis and plan: [`docs/plans/identity/00-plano-geral.md`](../docs/plans/identity/00-plano-geral.md) (pt-BR)

## Context

go-nitro ships authentication primitives (`nitro.NewAuth` + `AuthRoutes`, JWT, sessions, OAuth2/OIDC, BFF,
`RequireRole`) but no complete account lifecycle: e-mail verification, password reset and change, e-mail
change, MFA, per-device sessions, re-authentication, SQL persistence, permissions or record-level policies.
Every app re-implements these, and the hardened reference (pgharbor `modules/auth`) is app-specific.

## Decisions

1. **Separate module.** `github.com/rodrigocelsius/go-nitro/identity/v2`, versioned and released with the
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
- Out of scope: SCIM, SAML, acting as an OAuth server, device authorization grant.
