# Migração da v2 para a v3

**Idioma:** [Português](migration-v3.md) · [English](../../guide/migration-v3.md)

A versão 3 muda os caminhos de import e remove nomes duplicados. Rotas, JSON, tabelas, variáveis de ambiente e padrões
continuam iguais: não há migração de dados.

A versão 3 exige **Go 1.27** ou mais novo: atualize antes o seu Go, o CI e as imagens Docker (`golang:1.27-alpine`).

## Em três comandos

```bash
go install github.com/rodrigocelsius/go-nitro/cmd/nitrogen/v3@latest
nitrogen upgrade --dry-run     # lista os arquivos
nitrogen upgrade               # imports, go.mod (versão do Go, requires, replaces locais), métodos renomeados
go mod tidy && go vet ./... && go test ./...
```

Faça um commit antes. O comando altera só aquilo de que tem certeza e imprime uma linha `review`, com arquivo e linha,
para o restante. `--dir` aponta outro diretório; todo `go.mod` abaixo dele é atualizado (monorepos).

## Imports

| v2 | v3 |
|----|----|
| `go-nitro/pkg/v2` | `go-nitro/v3` |
| `go-nitro/{domain,ports,usecases,queue,scheduler,resilience}/v2` | `go-nitro/core/v3/{…}` |
| `go-nitro/pkg/uuid/v2`, `go-nitro/pkg/convert/v2` | `go-nitro/core/v3/uuid`, `go-nitro/core/v3/convert` |
| `go-nitro/{identity,notify,webhooks,billing,storage}/…/v2` | `go-nitro/modules/{…}/…/v3` |
| `go-nitro/{adapters,data,blinq,codegen}/…/v2` | mesmo caminho, `/v3` |

## Métodos de `*nitro.Ctx`

| Removido | Use | Reescrito pelo `upgrade` |
|----------|-----|:---:|
| `BindJSON` | `BodyJSON` | sim |
| `QueryIntDefault`, `QueryFloat64Default`, `QueryBool` | `Int`, `Float`, `Bool` | sim |
| `QueryInt`, `QueryFloat64` | `IntE`, `FloatE` (parâmetro ausente também é erro) | sim, com `review` |
| `IP`, `Fasthttp` | `ClientIP`, `FasthttpCtx` | sim |
| `OKOrNil` | `if err != nil { return err }; return c.OK(v)` | não |

## Funções

| Removida | Use |
|----------|-----|
| `nitro.RecoverMiddlewareWithDebug(b)` | `nitro.RecoverMiddleware(b)` |
| `nitro.CheckLeaksWithTimeout(t, d)`, `nitro.GoroutineCount()` | `nitro.CheckLeaks(t, d)`, `runtime.NumGoroutine()` |
| `nitro.Contains` | `slices.Contains` |
| `app.GetDomain` … `app.PatchDomain`, `UseDomain`, `UsePostDomain`, `DomainHandler` | `app.Get` … com um `nitro.Handler` |
| `app.EnableMetrics` | `app.Metrics` |
| módulos `data/repository`, `adapters/log`, `codegen/router` | `sqladapter.RepositoryFor[T]`, `app.Logger`, nada (o router dispensa código gerado) |

## Mudanças de comportamento

1. **`Roles` protege todo Command.** Na v2, `Roles` em um Command sem `:id` (`POST /orders/purge`) era ignorado, e
   qualquer um que alcançasse a rota podia executá-lo. Agora a resposta é `403`. **Se você continuar na v2, confira o
   papel dentro da função ou em `ResourceConfig.Middleware`.**
2. **Um `*ResourceConfig` pode ser compartilhado.** Na v2, o primeiro Resource gravava nele a chave de cache e os
   filtros, e o segundo podia responder linhas do primeiro. Na v2, crie uma config por Resource.
3. **`OwnerCheck` e `TenantScope` recebem `*nitro.Ctx`** em vez de `*domain.Ctx`. Troque o tipo do parâmetro; em geral o
   import de `domain` deixa de ser necessário.
4. **`Cmd`, `Q`, `Rules` e `When` não causam panic.** Assinatura errada é erro de configuração em `Listen`/`app.Err()`.
   Isso inclui enganos que a v2 aceitava em silêncio, como `When` em um Command sem `:id`.
5. **Falha de banco em um Command responde `500`**, não `404`.

## Novidades opcionais

```go
app.Run() // PORT ou :8080; mostra o erro de configuração e encerra

app.Resource(&Order{}, store, &nitro.ResourceConfig{
    BeforeWrite: nitro.On(func(ctx context.Context, o *Order) error { return o.Normalize() }),
    AfterCommit: nitro.OnSaved(func(ctx context.Context, action string, o *Order) { notify(o) }),
    OwnerCheck:  nitro.Owner(func(c *nitro.Ctx, o *Order) bool { return o.UserID == c.UserID() }),
})
```

`nitro.ValidationError`, `nitro.ValidationFailedError` e `nitro.ServiceUnavailable(msg)` dispensam o import de
`core/domain`.
