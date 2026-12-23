# Filosofia

**Idioma:** [Português](philosophy.md) · [English](../../guide/philosophy.md)

> Menos código, menos alocações, mais velocidade. Tudo começa e termina em `c`.

1. **Um import.** `nitro "github.com/rodrigocelsius/go-nitro/v3"` é tudo de que um app HTTP precisa.
2. **Sucesso é um método do contexto; falha é um erro retornado.** `return c.OK(user)`; `return nitro.NotFound("usuário não encontrado")`.
3. **Convenção sobre configuração.** Rotas, colunas, isolamento por tenant e logs têm um padrão cada, listados em
   [convenções](conventions.md). Você escreve só o que for diferente.
4. **Seguro por padrão.** Headers de segurança, limite de corpo, recover e request id já vêm ligados; um Resource sem
   autenticação não sobe em produção.
5. **Erros aparecem na inicialização.** Erro de configuração nunca vira panic: `app.Run()` mostra e encerra, `Listen` devolve.
6. **Um nome para cada coisa.** A versão 3 removeu os sinônimos ([migração](migration-v3.md)).
7. **BLinq por padrão, nunca à força.** GORM, sqlx, sqlc e SQL puro funcionam pelo mesmo Gateway.

```go
app.Post("/users", func(c *nitro.Ctx) error {
    in, err := nitro.Parse[User](c) // defaults → transform → validate
    if err != nil {
        return err // 400 ou 422, com os erros por campo
    }
    return c.Created(in)
})
```

## Veja também

- [Request](request.md) · [Responses](responses.md) · [Errors](errors.md) · [Arquitetura](architecture.md)
