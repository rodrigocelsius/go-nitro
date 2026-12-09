// Package identity gives a go-nitro app complete, headless account management
// and authorization: sign-up, e-mail verification, login and logout, password
// recovery and change, e-mail change, re-authentication ("sudo"), per-device
// sessions, MFA, and roles/permissions/policies — mounted with one call.
//
//	az := authz.MustNew(perms, roles)
//	id, err := identity.New(cfg, identity.WithAuthorizer(az))
//	id.Mount(app, "/auth")
//	app.SetDefaultResourceMiddleware(id.Middleware())
//
// Guides: docs/guide/identity.md and docs/guide/authorization.md.
//
// The module owns the auth_* tables (accounts, tokens, sessions, recovery
// codes, linked identities, role assignments). The app links its own profile
// to an account through Hooks.OnRegister, which runs in the same transaction.
//
// Browsers authenticate with a __Host- session cookie; APIs and mobile clients
// use a short-lived access JWT (EdDSA by default, published at
// /.well-known/jwks.json) plus a rotating refresh token. Both kinds live in the
// same auth_sessions table, so the device list, logout and revocation are one.
// Passwords are hashed with argon2id; legacy bcrypt hashes are accepted and
// re-hashed on login.
//
// # Packages
//
//	identity                     Identity, Config, service flows, HTTP (Mount,
//	                             Middleware), memory store and limiter, argon2id,
//	                             JWT + JWKS, log/SMTP mailers, events
//	identity/authz               permissions, roles, policies, middlewares
//	identity/otp                 TOTP (RFC 6238) and recovery codes
//	identity/identitytest        fake clock, capturing mailer, test client
//
// Optional submodules keep heavy dependencies out of this module:
//
//	identity/sqlstore            SQL store (BLinq) + migrations
//	identity/redislimiter        Redis/Valkey limiter
//	identity/passkey             passkeys (WebAuthn, go-webauthn)
//
// Design decisions are recorded in ADR.md next to this file.
package identity
