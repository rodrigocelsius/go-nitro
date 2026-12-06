# F2 — Persistência e produção

Objetivo: rodar em produção com banco, vários réplicas e e-mail real.

## Entregas

- [ ] Submódulo `identity/sqlstore`: implementação do `Store` com BLinq (`sqladapter`), transação ambiente (`InTx`), prefixo de tabela configurável.
- [ ] Migrations goose embutidas (`sqlstore.Migrations`, `sqlstore.Migrate(ctx, db)`), compatíveis com Postgres e SQLite.
- [ ] Testes do `sqlstore` em SQLite em memória (sem Docker) e em Postgres real quando `NITRO_TEST_POSTGRES_URL` estiver definido.
- [ ] Teste de conformidade compartilhado (`identitytest.StoreSuite`) executado contra memória e SQL.
- [ ] Submódulo `identity/redislimiter`: limiter Redis/Valkey (INCR + PEXPIRE atômico via script), fallback em memória quando o Redis cai.
- [ ] Mailer SMTP (`SMTPMailer`, STARTTLS/TLS, `SMTP_URL`), envio após o commit.
- [ ] Auditoria: `Store.RecordEvent` + `GET {prefix}/me/activity` (últimos eventos da própria conta).
- [ ] Config por ambiente (`identity.ConfigFromEnv` / `nitro.ConfigOf`): `IDENTITY_SECRET`, `IDENTITY_ISSUER`, `IDENTITY_APP_URL`, TTLs, origens confiáveis, `SMTP_URL`.
- [ ] Spans OTEL nos fluxos (sem PII sensível).

## Conclusão

- Status: ⬜
- Commit: —
