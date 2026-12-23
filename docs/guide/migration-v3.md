# Migrating from v2 to v3

**Language:** [English](migration-v3.md) · [Português](../pt/guide/migration-v3.md)

Version 3 changes import paths and removes duplicate names. Routes, JSON, database tables, environment variables and
defaults stay the same: no migration of data is needed.

Version 3 needs **Go 1.27** or newer: update your toolchain, CI and Docker images (`golang:1.27-alpine`) first.

## In three commands

```bash
go install github.com/rodrigocelsius/go-nitro/cmd/nitrogen/v3@latest
nitrogen upgrade --dry-run     # lists the files
nitrogen upgrade               # imports, go.mod (Go version, requires, local replaces), renamed methods
go mod tidy && go vet ./... && go test ./...
```

Commit before running it. The command changes only what it is sure about and prints a `review` line, with file and
line, for the rest. `--dir` points at another directory; every `go.mod` below it is upgraded (monorepos).

## Imports

| v2 | v3 |
|----|----|
| `go-nitro/pkg/v2` | `go-nitro/v3` |
| `go-nitro/{domain,ports,usecases,queue,scheduler,resilience}/v2` | `go-nitro/core/v3/{…}` |
| `go-nitro/pkg/uuid/v2`, `go-nitro/pkg/convert/v2` | `go-nitro/core/v3/uuid`, `go-nitro/core/v3/convert` |
| `go-nitro/{identity,notify,webhooks,billing,storage}/…/v2` | `go-nitro/modules/{…}/…/v3` |
| `go-nitro/{adapters,data,blinq,codegen}/…/v2` | same path, `/v3` |

## Methods of `*nitro.Ctx`

| Removed | Use | Rewritten by `upgrade` |
|---------|-----|:---:|
| `BindJSON` | `BodyJSON` | yes |
| `QueryIntDefault`, `QueryFloat64Default`, `QueryBool` | `Int`, `Float`, `Bool` | yes |
| `QueryInt`, `QueryFloat64` | `IntE`, `FloatE` (a missing parameter is an error too) | yes, with `review` |
| `IP`, `Fasthttp` | `ClientIP`, `FasthttpCtx` | yes |
| `OKOrNil` | `if err != nil { return err }; return c.OK(v)` | no |

## Functions

| Removed | Use |
|---------|-----|
| `nitro.RecoverMiddlewareWithDebug(b)` | `nitro.RecoverMiddleware(b)` |
| `nitro.CheckLeaksWithTimeout(t, d)`, `nitro.GoroutineCount()` | `nitro.CheckLeaks(t, d)`, `runtime.NumGoroutine()` |
| `nitro.Contains` | `slices.Contains` |
| `app.GetDomain` … `app.PatchDomain`, `UseDomain`, `UsePostDomain`, `DomainHandler` | `app.Get` … with a `nitro.Handler` |
| `app.EnableMetrics` | `app.Metrics` |
| modules `data/repository`, `adapters/log`, `codegen/router` | `sqladapter.RepositoryFor[T]`, `app.Logger`, nothing (the router needs no generated code) |

## Behaviour changes

1. **`Roles` protects every Command.** In v2, `Roles` on a Command without `:id` (`POST /orders/purge`) was ignored and
   anyone who reached the route could run it. Now it answers `403`. **If you stay on v2, check the role inside the
   function or in `ResourceConfig.Middleware`.**
2. **A `*ResourceConfig` can be shared.** In v2 the first Resource wrote its cache key and filters into it, so the
   second one could answer rows of the first. In v2, build one config per Resource.
3. **`OwnerCheck` and `TenantScope` receive `*nitro.Ctx`** instead of `*domain.Ctx`. Change the parameter type; the
   `domain` import usually goes away.
4. **`Cmd`, `Q`, `Rules` and `When` do not panic.** A wrong signature is a configuration error from `Listen`/`app.Err()`.
   It includes mistakes v2 accepted in silence, such as `When` on a Command without `:id`.
5. **A database failure in a Command answers `500`**, not `404`.

## New, optional

```go
app.Run() // PORT or :8080; prints the configuration error and exits

app.Resource(&Order{}, store, &nitro.ResourceConfig{
    BeforeWrite: nitro.On(func(ctx context.Context, o *Order) error { return o.Normalize() }),
    AfterCommit: nitro.OnSaved(func(ctx context.Context, action string, o *Order) { notify(o) }),
    OwnerCheck:  nitro.Owner(func(c *nitro.Ctx, o *Order) bool { return o.UserID == c.UserID() }),
})
```

`nitro.ValidationError`, `nitro.ValidationFailedError` and `nitro.ServiceUnavailable(msg)` replace the need to import
`core/domain`.
