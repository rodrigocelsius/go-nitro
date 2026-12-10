# Segurança — testes extensivos de `identity`, `webhooks`, `notify` e `billing`

Fase final, depois dos três módulos novos e antes do release `v2.5.0`. Cada módulo já fecha com os próprios testes
de segurança (W4, N5, B6); esta fase olha o conjunto: as integrações entre módulos, ataques que atravessam mais de
um, e uma rodada de ferramentas e revisão adversarial.

Decisões (2026-12-06):

| # | Decisão |
|---|---------|
| S-D1 | Referências: OWASP ASVS 5.0 (V6–V8 e os capítulos de validação, API, configuração e lógica de negócio), OWASP Webhook Security Cheat Sheet, OWASP SSRF Prevention, PCI DSS (escopo: nada de cartão no app). |
| S-D2 | Tudo vira teste automatizado no repositório (regressão), não relatório solto. Fuzz curto no CI de PR e longo em job noturno. |
| S-D3 | Achados corrigidos na própria fase; o relatório fica em [`docs/security/2026-12-modules.md`](../../security/2026-12-modules.md) com status de cada item. |
| S-D4 | O identity entra de novo (regressões e integração com os módulos novos). |

## Status

| Fase | Arquivo | Status | Commit |
|------|---------|--------|--------|
| S1 — Modelo de ameaças | [`S1-modelo-ameacas.md`](S1-modelo-ameacas.md) | ✅ concluída | `73994d4` |
| S2 — Suítes de ataque | [`S2-suites-ataque.md`](S2-suites-ataque.md) | ✅ concluída | `bfb1e25` |
| S3 — Fuzz, concorrência e ferramentas | [`S3-fuzz-ferramentas.md`](S3-fuzz-ferramentas.md) | ✅ concluída | `79e8d26` |
| S4 — Revisão, correções e relatório | [`S4-revisao-relatorio.md`](S4-revisao-relatorio.md) | ✅ concluída | `c8187ed` |

Legenda: ⬜ pendente · ⏳ em andamento · ✅ concluída
