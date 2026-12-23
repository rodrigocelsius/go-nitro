# Convenções

**Idioma:** [Português](conventions.md) · [English](../../guide/conventions.md)

O Nitro funciona sem configuração. Cada padrão abaixo é coberto pelo contrato executável `coc_contract_test.go`; mudar um
deles é uma mudança incompatível.

| Área | Convenção | Como trocar |
|------|-----------|-------------|
| Porta | `app.Run()` usa `PORT`, senão `:8080` | `app.Run(":9000")` |
| Ambiente | `Config.Env`, senão `NITRO_ENV` (`development`\|`dev`\|`local`), senão produção | `Config.Env` |
| Rota do Resource | plural em snake_case do model / `TableName()` (`Person` → `/people`) | `ResourceConfig.Path`, `nitro.RegisterPlural` |
| Nomes | `json` / `db` em snake_case do campo Go | tags explícitas |
| Multi-tenant | model com coluna `tenant_id` é isolado sozinho (lista, leitura, escrita, criação) | `NoTenantScope: true` |
| Origem do tenant | claim `tenant_id` do JWT (também `tenantId`, `tid`, `org_id`, `organization_id`); o header `X-Tenant-ID` é **ignorado** | `TenantConfig.AllowHeader` |
| IP do cliente | `c.ClientIP()` só confia nos headers de proxies privados ou de loopback | `Config.TrustedProxies` |
| Rate limit | por `c.ClientIP()` | `nitro.RateLimitWith` |
| Headers de segurança | ligados | `Config.DisableDefaults` |
| Request ID | UUIDv7 em `X-Request-ID` | envie o seu |
| Erros | `{"error": "..."}`; RFC 9457 com `nitro.ProblemDetails()` | `Config.ErrorHandler` |
| Erros de configuração | nunca causam panic: `app.Run()` mostra e encerra; `app.Err()` / `Listen` devolvem | — |
| Handlers tipados | path e query entram nos campos pelo nome JSON; o corpo, por JSON | tags |
| Logs | um formato para HTTP e banco: `NITRO_LOG_FORMAT=text\|json`, `NITRO_LOG_LEVEL`; 4xx é WARN, 5xx é ERROR; consultas são DEBUG, e as lentas (`NITRO_DB_SLOW_MS`, 200) WARN | `LoggerConfig` |
| Método errado | rota que existe em outro método responde **405** com `Allow` | — |

## Filtros da lista

Para cada campo em `Filterable`: `?name=Pen`, `?unit_price_gte=10&unit_price_lt=50`, `?name_contains=pe`,
`?name_icontains=PE` (sufixos `gt gte lt lte contains icontains`). `FilterRules` acrescenta parâmetros com nome (`?q=`).
Ordenação: `?sort=-unit_price`. O repositório em memória aplica os mesmos operadores que os stores SQL.

## Middleware em uma linha

```go
app.CORS().Compress().Timeout(10 * time.Second).RateLimit(100, time.Minute)
app.ETag().ResponseTime()          // ETag() antes de Compress()
app.Use(nitro.RedirectHTTPS())     // 308, menos em loopback
app.Get("/admin", h, nitro.BasicAuth(map[string]string{"admin": pw}))
app.Get("/v1/x", h, nitro.APIKeyAuth(key))   // X-API-Key ou Bearer
app.Use(nitro.Skip(func(c *nitro.Ctx) bool { return c.Path() == "/health" }, auth))
```

Nomes removidos: [guia de migração](migration-v3.md).
