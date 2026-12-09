# `notify` — acompanhamento da implementação

Plano completo e análise (notification_saas, Laravel, Noticed, Goravel, Knock/Novu): [`00-plano-geral.md`](00-plano-geral.md).

Decisões (2026-12-06, escolhidas automaticamente conforme pedido do usuário):

| # | Decisão |
|---|---------|
| D1 | Módulo novo `notify/` (`github.com/rodrigocelsius/go-nitro/notify/v2`); store SQL em `notify/sqlstore`; canais com SDK de terceiros em submódulos. |
| D2 | Tipos declarados em código com categoria e canais; templates em `embed.FS` por canal e idioma, validados no boot. Sem templates editáveis por usuário. |
| D3 | Entrega durável pelo próprio store (mesmo desenho de lease dos webhooks); `inapp` entrega na hora. |
| D4 | Canais do núcleo: mail, inapp, chat (Slack/Discord/Teams/Google Chat), log e ponte webhook por gancho; SMS (Twilio), push (FCM, Web Push) e WhatsApp em submódulos. |
| D5 | Preferências por categoria × canal; categorias `Required` (segurança/transacional) não podem ser desligadas no e-mail; descadastro um-clique (RFC 8058). |
| D6 | Feed in-app com API + SSE; Redis pub/sub opcional para várias réplicas. |
| D7 | Só dependência entre módulos: `notify` → `webhooks/safehttp`. Ponte com identity e webhooks gerada pela CLI. |

Regras de execução: as mesmas do [índice de planos](../README.md).

## Status

| Fase | Arquivo | Status | Commit |
|------|---------|--------|--------|
| N0 — Preparação | [`N0-preparacao.md`](N0-preparacao.md) | ✅ concluída | `cebb545` |
| N1 — Núcleo | [`N1-nucleo.md`](N1-nucleo.md) | ✅ concluída | `98a56af` |
| N2 — Persistência, feed e preferências | [`N2-persistencia-feed.md`](N2-persistencia-feed.md) | ✅ concluída | `ea25883` |
| N3 — Chat e integrações | [`N3-chat-identity.md`](N3-chat-identity.md) | ✅ concluída | `dc24a26` |
| N4 — Canais extras | [`N4-canais-extras.md`](N4-canais-extras.md) | ✅ concluída | `a566f6a`…`5d4dae1` |
| N5 — CLI, docs e segurança | [`N5-cli-docs-seguranca.md`](N5-cli-docs-seguranca.md) | ✅ concluída | `644a011`…(este commit) |

Legenda: ⬜ pendente · ⏳ em andamento · ✅ concluída
