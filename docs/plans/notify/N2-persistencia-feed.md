# N2 — Persistência, feed e preferências

- [ ] `notify/sqlstore` (BLinq, `ntf_*`, migrations Postgres/SQLite, `Migrate`), `StoreSuite` em memória/SQLite/Postgres.
- [ ] Feed: `Mount` com as rotas da seção 5.3 (paginação por cursor, contador, ler/ler tudo/arquivar), filtrado por destinatário e tenant.
- [ ] SSE `GET /stream` (hub em processo, limite de conexões por usuário, heartbeat); Redis pub/sub opcional.
- [ ] Preferências por categoria × canal; `Required`; descadastro por token HMAC + um-clique (RFC 8058).
- [ ] Digest (janela por tipo) e atraso (`SendAt`); limite por destinatário por canal externo.
- [ ] Retenção do feed e das entregas; OTEL (entregas por canal/resultado, atraso da fila).

## Conclusão

- Status: ⬜
- Commit: —
