# Security notes

See also [`AUDIT.md`](AUDIT.md), and for the identity, webhooks, notify and billing modules the [threat model](threat-model-modules.md) and the [December 2026 review](2026-12-modules.md). Review of the framework for version 3: [`2026-12-v3-review.md`](2026-12-v3-review.md).

## Diagnostics endpoints (pprof, dashboard)

`SetupPprof(app, authMiddleware...)` and `app.Dashboard(prefix, authMiddleware...)` expose runtime internals. In production (`NITRO_ENV=production`) the app **does not start unless at least one auth middleware is passed**. Example:

```go
admin := jwtMiddleware // any nitro.Handler that restricts access to operators
nitroadapter.SetupPprof(fastApp, admin) // fastApp = the adapter *App behind nitro.App
app.Dashboard("/_nitro", admin)
```

Profiles are capped at 30 s and one profile may run at a time.
