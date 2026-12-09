# B4 — HTTP, entitlements e SQL

- [x] `Mount` (rotas do cliente, seção 5.4) e `MountAdmin` (`billing.admin`; reembolso, crédito, marcar paga e anular exigem sudo do identity e geram auditoria).
- [x] Entitlements: `Require`, `Within`, `RequireActive`, `billing.Of(c)` com cache invalidado em mudanças; códigos `PAYMENT_REQUIRED`, `PLAN_UPGRADE_REQUIRED`, `PLAN_LIMIT_REACHED`.
- [x] Fatura em HTML (template) e link de pagamento.
- [x] `billing/sqlstore` (BLinq, `bil_*`, migrations Postgres/SQLite, `Migrate`), `StoreSuite` em memória/SQLite/Postgres; fluxo completo em Postgres real.
- [x] OTEL: faturas emitidas, cobranças por resultado, receita por moeda (métrica), duração da rodada.
- [x] Testes HTTP: matriz rota × papel × tenant (IDOR), prévia ≡ resultado real, entitlements por plano.

## Notas

- `WithOwnerOf` (opção de `New`) é a única fonte do dono; `Mount(app, "/billing", AuthorizeWith, Use,
  CustomerOf)` monta as rotas da seção 5.4 (mais `PUT /customer` e `POST /coupon`), `GET /plans` público e os
  webhooks. Sem `AuthorizeWith`, todo membro do dono lê e gerencia; com ele, `billing.read`/`billing.manage`.
  `POST /subscription` assina ou troca conforme exista assinatura; `?preview=true` roda o mesmo código
  numa transação desfeita.
- `MountAdmin(app, "/admin/billing", AuthorizeWith, Sudo, ActorOf)` exige `billing.admin` (entra em pânico
  sem `AuthorizeWith`); crédito, cobrança avulsa, cupom, marcar paga, anular e reembolso passam pelos
  middlewares de `Sudo` e geram `billing.audit` com o ator. P2: o billing não importa o identity — o
  `nitrogen install billing` liga `Sudo(id.RequireSudo())`, middleware novo do identity (403
  `REAUTH_REQUIRED` fora da janela de sudo; chaves de API nunca passam).
- Entitlements: `b.Of(c)` (cache de 30 s por dono, invalidado por qualquer evento do dono neste processo),
  `RequireActive()` (402 só para `suspended`; `past_due` mantém acesso), `Require(features...)` (403
  `PLAN_UPGRADE_REQUIRED` com o plano mais barato que tem tudo), `Within(resource, count)` (403
  `PLAN_LIMIT_REACHED` com o plano mais barato com folga; limite ausente = não permitido, −1 = ilimitado).
- Fatura HTML (`RenderInvoice`, `?format=html`): `html/template` embutido, CSP `default-src 'none'`,
  `nosniff`, sem referrer; link de pagamento só https ou sob `AppURL`.
- Parâmetros de rota e query copiados (`strings.Clone`) dos buffers reaproveitados do fasthttp; ids
  validados por regex antes de ir ao banco (404).
- `billing/sqlstore` (submódulo): cada entidade inteira em `data` (JSON) e só as colunas consultadas ao lado.
  Atomicidade sem abortar a transação do Postgres: `INSERT … ON CONFLICT DO NOTHING` para uso idempotente,
  avisos e eventos de provedor; `UPDATE … SET n = n + 1 … RETURNING n` na sequência de faturas (linha
  travada até o commit: sem número repetido nem buraco); `redemptions + 1` condicional no cupom; lease por
  upsert com `WHERE`; `live` (cliente enquanto não cancelada) e `period_key` únicos impedem segunda
  assinatura viva e período faturado duas vezes. Os campos que o JSON da API esconde (`ProviderID`,
  `ProviderRef`, `TrialNoticeSent`) vivem nas colunas.
- OTEL pela fachada `domain`: `billing.invoices.issued{currency}` e `billing.revenue{currency}` só após o
  commit, `billing.charges{result}`, `billing.round.duration_ms`; spans `billing.round`, `billing.collect`.
- Testes: `StoreSuite` em memória, SQLite e Postgres (`nitro-test-pg`); fluxo em Postgres com 20 clientes,
  8 rodadas concorrentes em 2 réplicas (uma fatura e uma cobrança por cliente, números únicos) e rollback
  da transação do app desfazendo o billing; matriz rota × papel × dono (anônimo 401, sem permissão 403,
  fatura de outro dono 404, corpo nunca escolhe o dono); ações de dinheiro sem sudo → 403 e auditoria com
  ator; prévia ≡ resultado real (assinar e trocar); entitlements por plano, carência e suspensão; HTML
  escapado; métricas.

## Conclusão

- Status: ✅
- Commit: `(este commit)`
