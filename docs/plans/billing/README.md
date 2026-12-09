# `billing` — acompanhamento da implementação

Plano completo e análise (pgharbor, pulse, fluxbase, Cashier, Lago/Kill Bill, Asaas, Mercado Pago): [`00-plano-geral.md`](00-plano-geral.md).

Decisões (2026-12-06, escolhidas automaticamente conforme pedido do usuário):

| # | Decisão |
|---|---------|
| D1 | Módulo novo `billing/` (`github.com/rodrigocelsius/go-nitro/billing/v2`), store SQL em `billing/sqlstore`. |
| D2 | Base: porte do domínio e dos casos de uso de `pgharbor/modules/billing`, como biblioteca dentro do app (sem serviço nem token próprio). |
| D3 | Dinheiro em `int64` (unidades menores; preço de medidor em milionésimos); quantidades em milésimos; nada de `float64`. |
| D4 | Ciclos mensal e anual; catálogo de planos com recursos e limites (entitlements) e middlewares `Require`/`Within`/`RequireActive`. |
| D5 | Dono da assinatura = tenant ou conta do identity (`Config.Owner`). |
| D6 | Provedores só com `net/http` (sem SDKs): manual e Stripe em B3; Asaas e Mercado Pago em B5. Webhook de provedor fraco é confirmado pela API. |
| D7 | NF-e, impostos e PDF fora do escopo (ganchos). |

Regras de execução: as mesmas do [índice de planos](../README.md).

## Status

| Fase | Arquivo | Status | Commit |
|------|---------|--------|--------|
| B0 — Preparação | [`B0-preparacao.md`](B0-preparacao.md) | ✅ concluída | `9bd09b5` |
| B1 — Domínio | [`B1-dominio.md`](B1-dominio.md) | ✅ concluída | `15ce183` |
| B2 — Serviço | [`B2-servico.md`](B2-servico.md) | ✅ concluída | `e88c832` |
| B3 — Provedores (manual, Stripe) | [`B3-provedores.md`](B3-provedores.md) | ✅ concluída | `0d1dec5` |
| B4 — HTTP, entitlements e SQL | [`B4-http-entitlements.md`](B4-http-entitlements.md) | ✅ concluída | `ccdd24f` |
| B5 — Provedores brasileiros | [`B5-provedores-br.md`](B5-provedores-br.md) | ✅ concluída | `7e6964e`, `d68963f` |
| B6 — CLI, docs e segurança | [`B6-cli-docs-seguranca.md`](B6-cli-docs-seguranca.md) | ✅ concluída | `(este commit)` |

Legenda: ⬜ pendente · ⏳ em andamento · ✅ concluída
