# W2 — Persistência e produção

- [ ] Submódulo `webhooks/sqlstore` (BLinq): tabelas `wh_*` com prefixo configurável, migrations goose em template (Postgres/SQLite), `Migrate` com tabela de versões própria; índices de reserva (`status, next_at`) e de idempotência (`tenant_id, idempotency_key`).
- [ ] Lease por UPDATE condicional no SQL; teste de concorrência com várias conexões em Postgres real.
- [ ] `StoreSuite` (memória, SQLite, Postgres via `NITRO_TEST_POSTGRES_URL`).
- [ ] Segredos selados (AES-256-GCM, HKDF de `WEBHOOKS_SECRET`, id do endpoint como AAD); rotação com `prev_secret` por 24 h e dupla assinatura.
- [ ] Desativação automática após `DisableAfter` de falhas contínuas; evento `endpoint.disabled`; `message.failed` ao esgotar.
- [ ] Laço de manutenção: retenção (mensagens/tentativas antigas), leases expirados.
- [ ] OTEL: span por tentativa, métricas (resultado, latência, atraso da fila, pendentes); logs sem segredos nem corpo.

## Conclusão

- Status: ⬜
- Commit: —
