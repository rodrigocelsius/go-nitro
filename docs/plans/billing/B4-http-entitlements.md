# B4 — HTTP, entitlements e SQL

- [ ] `Mount` (rotas do cliente, seção 5.4) e `MountAdmin` (`billing.admin`; reembolso, crédito, marcar paga e anular exigem sudo do identity e geram auditoria).
- [ ] Entitlements: `Require`, `Within`, `RequireActive`, `billing.Of(c)` com cache invalidado em mudanças; códigos `PAYMENT_REQUIRED`, `PLAN_UPGRADE_REQUIRED`, `PLAN_LIMIT_REACHED`.
- [ ] Fatura em HTML (template) e link de pagamento.
- [ ] `billing/sqlstore` (BLinq, `bil_*`, migrations Postgres/SQLite, `Migrate`), `StoreSuite` em memória/SQLite/Postgres; fluxo completo em Postgres real.
- [ ] OTEL: faturas emitidas, cobranças por resultado, receita por moeda (métrica), duração da rodada.
- [ ] Testes HTTP: matriz rota × papel × tenant (IDOR), prévia ≡ resultado real, entitlements por plano.

## Conclusão

- Status: ⬜
- Commit: —
