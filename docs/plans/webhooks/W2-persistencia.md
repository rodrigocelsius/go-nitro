# W2 — Persistência e produção

- [x] Submódulo `webhooks/sqlstore` (BLinq): tabelas `wh_*` com prefixo configurável, migrations goose em template (Postgres/SQLite), `Migrate` com tabela de versões própria; índices de reserva (`status, next_at`) e de idempotência (`tenant_id, idempotency_key`).
- [x] Lease por UPDATE condicional no SQL; teste de concorrência com várias conexões em Postgres real.
- [x] `StoreSuite` (memória, SQLite, Postgres via `NITRO_TEST_POSTGRES_URL`).
- [x] Segredos selados (AES-256-GCM, HKDF de `WEBHOOKS_SECRET`, id do endpoint como AAD); rotação com `prev_secret` por 24 h e dupla assinatura.
- [x] Desativação automática após `DisableAfter` de falhas contínuas; evento `endpoint.disabled`; `message.failed` ao esgotar.
- [x] Laço de manutenção: retenção (mensagens/tentativas antigas), leases expirados.
- [x] OTEL: span por tentativa, métricas (resultado, latência, atraso da fila, pendentes); logs sem segredos nem corpo.

Notas: a reserva no SQL lê candidatos (`status=pending`, `next_at<=now`, lease livre ou vencido) e toma cada um com
`UPDATE … WHERE id=? AND status='pending' AND (lease_until IS NULL OR lease_until<=now)` — sem `SKIP LOCKED`, para
valer igual em SQLite e Postgres; no Postgres o segundo UPDATE reavalia o WHERE depois do lock e não pega nada.
Testado com 8 goroutines na suíte (200 entregas, cada uma reservada uma vez) e com 4 instâncias × 4 workers em
Postgres real (300 mensagens, publicadas dentro do `db.InTx` do app, cada uma entregue uma vez). A chave de
idempotência é `NULL` quando vazia (o índice único ignora) e há `Count` antes do INSERT (no Postgres um INSERT que
falha aborta a transação do app). Retenção apaga em lotes de 500 (tentativas → entregas → mensagens) sem depender
de `ON DELETE CASCADE` (o SQLite pode estar sem `foreign_keys`). Leases vencidos não precisam de varredura: voltam
a ser reserváveis. OTEL pela fachada `domain` (`webhooks.attempt` com resultado e status; métricas
`webhooks.attempts{result}`, `webhooks.attempt.latency_ms`, `webhooks.queue.delay_ms`,
`webhooks.deliveries.pending`, `webhooks.published{event_type}`); teste garante que logs não têm segredo, corpo,
query string da URL nem resposta do receptor. Segredo mestre trocado: nada é enviado (entrega adiada, erro no log).
O commit do código saiu antes do CHANGELOG/plano e com um aviso do staticcheck num teste; o commit seguinte completa.

## Conclusão

- Status: ✅
- Commits: `26530b2` (código), (este commit) (docs + correção do staticcheck)
