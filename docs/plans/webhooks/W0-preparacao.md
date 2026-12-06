# W0 — Preparação

- [ ] `webhooks/go.mod` (`github.com/rodrigocelsius/go-nitro/webhooks/v2`) com `replace` locais e requires em `v2.3.0`; pacote vazio compilando; CI encontra o módulo.
- [ ] `webhooks/ADR.md` com as decisões D1–D7 do README.
- [ ] Contratos: `Store` (endpoints, mensagens, entregas com lease, tentativas, retenção), `Catalog`, `Config` (`WEBHOOKS_SECRET`, schedule, timeouts, limites), `Hooks`.
- [ ] `CHANGELOG.md` (Unreleased).

## Conclusão

- Status: ⬜
- Commit: —
