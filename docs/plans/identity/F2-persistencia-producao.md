# F2 — Persistência e produção

Objetivo: rodar em produção com banco, vários réplicas e e-mail real.

## Entregas

- [x] Submódulo `identity/sqlstore`: implementação do `Store` com BLinq (`sqladapter`), transação ambiente (`InTx`), prefixo de tabela configurável.
- [x] Migrations goose embutidas (`sqlstore.Migrations`, `sqlstore.Migrate(ctx, db)`), compatíveis com Postgres e SQLite.
- [x] Testes do `sqlstore` em SQLite em memória (sem Docker) e em Postgres real quando `NITRO_TEST_POSTGRES_URL` estiver definido.
- [x] Teste de conformidade compartilhado (`identitytest.StoreSuite`) executado contra memória e SQL.
- [x] Submódulo `identity/redislimiter`: limiter Redis/Valkey (INCR + PEXPIRE atômico via script), fallback em memória quando o Redis cai.
- [x] Mailer SMTP (`SMTPMailer`, STARTTLS/TLS, `SMTP_URL`), envio após o commit.
- [x] Auditoria: `Store.RecordEvent` + `GET {prefix}/me/activity` (últimos eventos da própria conta).
- [x] Config por ambiente (`identity.ConfigFromEnv` / `nitro.ConfigOf`): `IDENTITY_SECRET`, `IDENTITY_ISSUER`, `IDENTITY_APP_URL`, TTLs, origens confiáveis, `SMTP_URL`.
- [x] Spans OTEL nos fluxos (sem PII sensível).

## Notas de implementação

- `identity/sqlstore` (módulo `.../identity/sqlstore/v2`): BLinq com `sqladapter.StoreOf` por tabela, `UpdateWhere`/`DeleteWhere`
  para escritas condicionais (CAS de `Session.Version`, consumo de token com `used_at IS NULL`: um vencedor sob concorrência)
  e verificação de expiração em Go, para não depender de comparação de timestamp por dialeto. Ids em `nitrouuid.UUID`
  (no Postgres a coluna UUID volta como `[16]byte`). Listas ordenadas por `created_at DESC, id DESC` (UUIDv7 desempata).
- Migrations: um template goose (`migrations/00001_identity.sql`) com prefixo e tipos por dialeto (`UUID`/`TIMESTAMPTZ` no
  Postgres, `TEXT`/`TIMESTAMP` no SQLite). `sqlstore.Migrate` grava versões em `<prefix>schema_migrations`, separado das
  migrations do app; `sqlstore.Migrations(dialect, prefix)` devolve o `fs.FS` para copiar ao projeto (F5: `nitrogen install`).
- `DeleteAccount` apaga filhos explicitamente: o SQLite não aplica `ON DELETE CASCADE` sem `PRAGMA foreign_keys`.
- `identitytest.StoreSuite` roda contra memória, SQLite e Postgres (`NITRO_TEST_POSTGRES_URL`; cada caso usa prefixo próprio).
- `identity/redislimiter`: script Lua `INCR` + `PTTL`/`PEXPIRE` (repara chave sem TTL); `Exceeded` via pipeline `GET`+`PTTL`;
  em erro do Redis cai no limiter em memória (`WithFallback`, `OnError`), sem liberar geral nem bloquear todos.
  Testes com miniredis e com Valkey real (`NITRO_TEST_REDIS_URL`), incluindo bloqueio de login visto por duas réplicas.
- SMTP: o remetente aceita nome de exibição (`App <no-reply@…>`); o envelope usa só o endereço. Testado com servidor falso
  (texto em loopback, STARTTLS + AUTH PLAIN, TLS implícito, certificado não confiável recusado, injeção CRLF recusada).
- Correção encontrada pelos testes de auditoria: `c.Header`, `c.Cookie`, `c.Param` e `c.ClientIP` do fasthttp devolvem
  views de buffers reutilizados. `Meta` e o `:id` de `DELETE /sessions/:id` agora são copiados, porque sobrevivem à
  requisição (eventos, auditoria, sessões, `Hooks.OnEvent`).

## Conclusão

- Status: ✅
- Commit: (este commit)
