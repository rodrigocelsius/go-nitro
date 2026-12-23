# Cache do Resource

**Idioma:** [Português](cache.md) · [English](../../guide/cache.md)

O `app.Resource` lê direto do repositório, a menos que haja cache configurado: `ResourceConfig.CacheTTL` para um cache
por processo, ou um cache compartilhado no App (`SetCache`), usado por todos os Resources.

| Modo | Quando | Comportamento |
|------|--------|---------------|
| Nenhum (padrão) | sem `CacheTTL` e sem cache no App | toda leitura vai ao repositório |
| L1, no processo | `ResourceConfig{CacheTTL: time.Minute}` | até 1024 entradas por Resource, uma só busca em faltas simultâneas, limpo a cada escrita |
| L2, compartilhado | `app.SetCache(nitro.RedisCache(client))` | `GET /:id` e páginas da lista lidas do Redis (TTL de 5 min); as escritas limpam para **todas as réplicas**. Se o Redis cair, as leituras vão ao banco e ele é ignorado por 30 s |
| Desligado | `ResourceConfig{NoCache: true}` | sempre o repositório, mesmo com cache no App |

## Regras

- **O cache por processo é opcional**: cada réplica tem o seu, então uma escrita na réplica A não limpa a B, e escritas
  fora do Resource não são percebidas. Use onde isso é aceitável (uma réplica, dados de referência).
- **Várias réplicas:** use o cache compartilhado.
- **Tenants:** as chaves incluem o filtro do tenant, e a leitura por id confere o tenant de novo; um nunca vê linhas do
  outro (`cache_tenant_isolation_test.go`).
- Valores vindos do cache são compartilhados: trate as entidades como somente leitura.
- Escritas, Commands e tudo dentro de `nitro.InTx` leem sempre do banco, e o cache é limpo de novo após o `COMMIT`.
- Uso direto: `nitro.CacheRepo(repo, ttl)`, `nitro.L2CacheRepo(repo, cache, "prefixo:", ttl)`,
  `nitro.Remember(cache, chave, ttl, fn)`, `nitro.Bust(cache, padrões...)`.

## Valkey

O [Valkey](https://valkey.io) é o fork BSD-3 do Redis 7.2 e fala o mesmo protocolo, então todo adapter de Redis o aceita:

```go
rdb, err := nitro.ValkeyClientFromEnv() // VALKEY_ADDR, senão REDIS_ADDR; nil quando nenhum existe
if err != nil {
    log.Fatal(err)
}
if rdb != nil {
    app.SetCache(nitro.ValkeyCache(rdb))
}
```

As variáveis `VALKEY_*` recorrem às `REDIS_*`, então trocar um pelo outro não muda o ambiente. `nitrogen install valkey`
acrescenta o serviço ao docker-compose e liga em `cmd/server`.
