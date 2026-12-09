# W0 — Preparação

- [x] `webhooks/go.mod` (`github.com/rodrigocelsius/go-nitro/webhooks/v2`) com `replace` locais e requires em `v2.3.0`; pacote vazio compilando; CI encontra o módulo.
- [x] `webhooks/ADR.md` com as decisões D1–D7 do README.
- [x] Contratos: `Store` (endpoints, mensagens, entregas com lease, tentativas, retenção), `Catalog`, `Config` (`WEBHOOKS_SECRET`, schedule, timeouts, limites), `Hooks`.
- [x] `CHANGELOG.md` (Unreleased).

Notas: os requires internos seguem a versão em lockstep (`v2.4.0` depois do commit de release do identity), não
`v2.3.0`. O `Store` já fixa o que W1–W3 usam: `CreateMessage` grava a mensagem com as entregas (fan-out na
publicação), `ClaimDeliveries`/`FinishDelivery` com dono do lease (`ErrLeaseLost`), `Requeue` (reenvio e
recuperação), `Purge` (retenção) e `Remember` (anti-replay de entrada). `webhook.test` entra sempre no catálogo.
Nomes de evento: minúsculas com ponto (`invoice.paid`), validados no `Define`.

## Conclusão

- Status: ✅
- Commit: (este commit)
