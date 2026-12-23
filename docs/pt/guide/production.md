# Checklist de produção

**Idioma:** [Português](production.md) · [English](../../guide/production.md)

O que o framework faz por você, o que você precisa definir e o que **ainda não foi verificado**.

## Já vem pronto

- Headers de segurança, `X-Request-ID`, recover, log de acesso, corpo de até 1 MiB, encerramento gracioso.
- Sondas `/health`, `/ready` e `/live` (`app.HealthCheck(nitro.NamedHealth("db", fn))`).
- Erros de configuração não causam panic: `app.Run()` mostra e encerra; `app.Err()` / `Listen` devolvem.
- `c.ClientIP()` já considera proxies privados.

## Você precisa definir

| Item | Como |
|------|------|
| `NITRO_ENV=production` (ou nada) | em desenvolvimento, o CORS é permissivo e os erros são detalhados |
| Autenticação em todo Resource | `app.SetDefaultResourceMiddleware(...)`; nunca `Public: true` em tudo |
| Isolamento por tenant | coluna `tenant_id` + claim no JWT; `X-Tenant-ID` continua desligado |
| Origens do CORS | `app.CORS(nitro.CORSConfig{AllowedOrigins: ...})`: `*` é recusado em produção |
| Proxies públicos | `Config.TrustedProxies`, só se o seu proxy não estiver em rede privada |
| Banco | `nitrogen install <driver>`, `MigrateUp` no boot, limites do pool no DSN |
| Cache entre réplicas | Redis (`SetCache`): [cache](cache.md) |
| Rate limit | `app.RateLimit(n, janela)` |

## O que foi verificado

- Nos testes deste repositório: núcleo HTTP, middleware, Resource, cache, isolamento por tenant, adapters de auth,
  scaffolds da CLI, store SQLite. O CI usa Postgres, MySQL, MariaDB e SQL Server reais e roda fuzzing curto.
- Não medido: Resource + banco real sob carga. Meça com o seu schema antes de dimensionar.
- Revisão externa de segurança: recomendada antes de expor ao público.
