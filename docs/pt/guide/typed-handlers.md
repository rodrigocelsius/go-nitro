# Handlers tipados, depreciação e Problem Details

**Idioma:** [Português](typed-handlers.md) · [English](../../guide/typed-handlers.md)

## `nitro.Handle`: entrada e saída tipadas

```go
type GetUser struct {
    ID int64 `validate:"required"` // vem de ":id" por convenção
}

app.Get("/users/:id", nitro.Handle(func(ctx context.Context, in *GetUser) (*User, error) {
    return users.Find(ctx, in.ID) // vira JSON 200
}))

app.Post("/users", nitro.Handle(createUser, 201)) // status opcional
```

- O corpo (JSON ou form), a query e o path entram nos campos pelo nome JSON/snake_case (`UnitPrice` ← `?unit_price=`).
  `query:"nome"` e `param:"nome"` trocam o nome; `"-"` desliga. Depois rodam as tags `validate:`.
- Devolva `nitro.Empty{}` (ou ponteiro nil) para `204`; use `nitro.Empty` como entrada quando não houver o que ler.
- `ctx` é o contexto da requisição. Não guarde o `*nitro.Ctx`; use `c.Detach()` para trabalho em segundo plano.

## Depreciar uma versão da API

```go
v1 := app.Group("/v1", nitro.Deprecated(time.Date(2027, 6, 30, 0, 0, 0, 0, time.UTC), "/v2"))
```

Acrescenta `Deprecation: true`, `Sunset: <data>` e `Link: </v2>; rel="successor-version"`.

## Erros RFC 9457

```go
app := nitro.New(nitro.Config{ErrorHandler: nitro.ProblemDetails()})
```

As respostas usam `application/problem+json`; erros internos nunca vazam.
