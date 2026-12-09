# `identity` — acompanhamento da implementação

Plano completo e análise (pgharbor, concorrentes, requisitos): [`00-plano-geral.md`](00-plano-geral.md).

Decisões aprovadas em 2026-12-05:

| # | Decisão |
|---|---------|
| D1 | Módulo novo `identity/` dentro do go-nitro (`github.com/rodrigocelsius/go-nitro/identity/v2`). |
| D2 | O módulo é dono das tabelas `auth_*`; o app liga o próprio perfil pela conta (`Hooks.OnRegister`, na mesma transação). |
| D3 | Cookie (navegador) **e** bearer + refresh (API/mobile) sobre a mesma tabela de sessões. |
| D4 | argon2id por padrão; hashes bcrypt legados aceitos e refeitos no login. |
| D5 | Papéis declarados em código por padrão; atribuições por conta, globais ou por tenant, guardadas no store. |
| D6 | Extras incluídos (F6): passkeys, link mágico/código por e-mail, login social, Casbin, organizações + API keys, HIBP. SCIM, SAML, OAuth server e device grant ficam fora. |
| D7 | Atualização do pgharbor para go-nitro v2.3.0 é tarefa separada, fora deste repositório. |

Regras de execução: cada fase termina com `go vet` + `go test -race` verdes em todos os módulos tocados, o
checklist da fase marcado aqui e no arquivo da fase, e **um commit + push na `main`**.

## Status

| Fase | Arquivo | Status | Commit |
|------|---------|--------|--------|
| F0 — Preparação | [`F0-preparacao.md`](F0-preparacao.md) | ✅ concluída | `aa734fc` |
| F1 — Núcleo de autenticação | [`F1-nucleo-autenticacao.md`](F1-nucleo-autenticacao.md) | ✅ concluída | `f42bbc1` |
| F2 — Persistência e produção | [`F2-persistencia-producao.md`](F2-persistencia-producao.md) | ✅ concluída | `481fd9f` |
| F3 — Autorização | [`F3-autorizacao.md`](F3-autorizacao.md) | ✅ concluída | `bbd1e7e` |
| F4 — MFA | [`F4-mfa.md`](F4-mfa.md) | ✅ concluída | `a5b46c0` |
| F5 — CLI, exemplo e docs | [`F5-cli-exemplo-docs.md`](F5-cli-exemplo-docs.md) | ✅ concluída | `3e25b4a` |
| F6 — Extras | [`F6-extras.md`](F6-extras.md) | ✅ concluída | F6.1 `3371eda`, F6.2 `bd9bc4e`, F6.3 `2bfd3c1`, F6.4 `7649631`, F6.5 `060dbc1`, F6.6 `cfab2b3` |
| F7 — Release | [`F7-release.md`](F7-release.md) | ⏳ pronta; tags aguardam confirmação | (este commit) |

Legenda: ⬜ pendente · ⏳ em andamento · ✅ concluída

Depois da F7: `webhooks` → `notify` → `billing` → segurança → release `v2.5.0` ([índice de planos](../README.md)).
