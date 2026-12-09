# `webhooks` — acompanhamento da implementação

Plano completo e análise (webhook_saas, pgharbor, Svix, Convoy, Standard Webhooks): [`00-plano-geral.md`](00-plano-geral.md).

Decisões (2026-12-06, escolhidas automaticamente conforme pedido do usuário):

| # | Decisão |
|---|---------|
| D1 | Módulo novo `webhooks/` (`github.com/rodrigocelsius/go-nitro/webhooks/v2`), store SQL no submódulo `webhooks/sqlstore`. |
| D2 | Formato Standard Webhooks (HMAC-SHA256 `v1`; Ed25519 `v1a` opcional), implementação própria validada pelos vetores da spec. |
| D3 | Entrega pelo próprio store (outbox + lease por UPDATE condicional), sem broker obrigatório; fan-out na publicação. |
| D4 | Schedule estilo Svix (imediato, 5 s, 5 min, 30 min, 2 h, 5 h, 10 h, 10 h) com jitter, `Retry-After`, 410 desativa, 3xx é falha, timeout 15 s. |
| D5 | `safehttp` (anti-SSRF no dial, IPv4/IPv6 completos) é pacote público, reusado por `notify` e `billing`. |
| D6 | Segredo mostrado só na criação/rotação, selado em repouso; rotação assina com os dois segredos por 24 h. |
| D7 | API de gestão por tenant via `identity/authz` (`webhooks.read`, `webhooks.manage`); UI de portal fica com o app. |

Regras de execução: as mesmas do [índice de planos](../README.md).

## Status

| Fase | Arquivo | Status | Commit |
|------|---------|--------|--------|
| W0 — Preparação | [`W0-preparacao.md`](W0-preparacao.md) | ✅ concluída | `5cd94f5` |
| W1 — Núcleo | [`W1-nucleo.md`](W1-nucleo.md) | ✅ concluída | `d17ebea` |
| W2 — Persistência e produção | [`W2-persistencia.md`](W2-persistencia.md) | ✅ concluída | `26530b2` + `2e6cc6c` |
| W3 — API de gestão e entrada | [`W3-api-entrada.md`](W3-api-entrada.md) | ✅ concluída | `26a6472` |
| W4 — CLI, docs e segurança | [`W4-cli-docs-seguranca.md`](W4-cli-docs-seguranca.md) | ✅ concluída | (este commit) |

Legenda: ⬜ pendente · ⏳ em andamento · ✅ concluída
