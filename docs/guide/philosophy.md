# Philosophy

**Language:** [English](philosophy.md) · [Português](../pt/guide/philosophy.md)

> Less code, fewer allocations, faster. Everything starts and ends on `c`.

1. **One import.** `nitro "github.com/rodrigocelsius/go-nitro/v3"` is all an HTTP app needs.
2. **Success is a method of the context, failure is a returned error.** `return c.OK(user)`; `return nitro.NotFound("user not found")`.
3. **Convention over configuration.** Paths, columns, tenant scoping and logs have one default each, listed in
   [conventions](conventions.md). You write only what differs.
4. **Safe by default.** Security headers, body limit, recover and request id are on; a Resource without
   authentication does not start in production.
5. **Mistakes surface at startup.** Configuration errors never panic: `app.Run()` prints them and exits, `Listen` returns them.
6. **One name per thing.** Version 3 removed the synonyms ([migration](migration-v3.md)).
7. **BLinq by default, never by force.** GORM, sqlx, sqlc and raw SQL work through the same Gateway.

```go
app.Post("/users", func(c *nitro.Ctx) error {
    in, err := nitro.Parse[User](c) // defaults → transform → validate
    if err != nil {
        return err // 400 or 422, with the field errors
    }
    return c.Created(in)
})
```

## See also

- [Request](request.md) · [Responses](responses.md) · [Errors](errors.md) · [Architecture](architecture.md)
