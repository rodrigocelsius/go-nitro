# Security Policy

## Secure by default

`nitro.New()` enables:

- Security headers (CSP, nosniff, frame deny, HSTS in production)
- Request ID
- Panic recovery
- Access logger
- 1 MiB max body
- Development CORS (`*`) when `EnvDevelopment`
- Startup refused when a Resource has no authentication in production (unless `Public: true`)
- Graceful shutdown on `Listen`

**Opt-in for APIs under abuse:** `app.UseStack(nitro.APIStack)` (RateLimit + Compress).

**Browser cookie forms:** CSRF via Web BFF or `StandaloneCSRFMiddleware` (not default for JSON APIs).

**Production CORS:** set `Config.Security.CORS.AllowedOrigins` (avoid `PublicStack` `*` in production when possible).

Technical audit (method, findings, mitigations): [`docs/security/AUDIT.md`](docs/security/AUDIT.md). Review of version 3:
[`docs/security/2026-12-v3-review.md`](docs/security/2026-12-v3-review.md).

## Modules: identity, webhooks, notify, billing

- Threat model: [`docs/security/threat-model-modules.md`](docs/security/threat-model-modules.md).
- Review of December 2026 (scope, method, findings, accepted risks):
  [`docs/security/2026-12-modules.md`](docs/security/2026-12-modules.md).
- Each guide ends with a security checklist that names the tests covering it.
- Build with the latest **Go 1.27** patch: older ones have known vulnerabilities in the standard library (`govulncheck` lists them).
- Production: keep the `*_DEVELOPMENT` flags false, set `BILLING_APP_URL`, and keep `IDENTITY_SECRET`,
  `NOTIFY_SECRET`, `WEBHOOKS_SECRET` and the provider secrets out of the repository (≥ 32 bytes, stable).

## Reporting a Vulnerability

If you discover a security vulnerability in Nitro, please report it responsibly.

**Do NOT open a public GitHub issue for security vulnerabilities.**

Instead, please email: `security@nitro.dev` (or use GitHub's private vulnerability reporting feature).

Include:
- Description of the vulnerability
- Steps to reproduce
- Potential impact
- Suggested fix (if any)

## Response Timeline

- **Acknowledgment**: Within 48 hours
- **Initial assessment**: Within 1 week
- **Fix or mitigation**: Within 30 days for critical vulnerabilities

## Scope

The following are in scope:
- The `github.com/rodrigocelsius/go-nitro/v3` Go module
- Built-in middleware (CORS, CSRF, JWT, Session, Rate Limit)
- Authentication adapters (JWT, OAuth2, Session, bcrypt)
- The fasthttp adapter
- The `identity`, `webhooks`, `notify` and `billing` modules, their `sqlstore` and provider modules, and the
  code `nitrogen install` generates for them

The following are out of scope:
- Third-party dependencies (report to their maintainers)
- Applications built with Nitro (report to the application developers)
- Social engineering attacks

## Supported Versions

| Version | Supported |
|---------|-----------|
| 3.x (latest) | Yes |
| 2.x | Security fixes only: upgrade, or see the workarounds in the review of version 3 |

We recommend always running the latest version.
