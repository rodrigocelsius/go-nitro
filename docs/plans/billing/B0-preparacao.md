# B0 — Preparação

- [x] `billing/go.mod` (`github.com/rodrigocelsius/go-nitro/billing/v2`), replaces locais, requires em `v2.3.0`; CI encontra o módulo.
- [x] `billing/ADR.md` com D1–D7 e a tabela de porte (arquivo do pgharbor → destino, o que muda).
- [x] Contratos: `Store`, `Provider`, `Config` (`BILLING_*`, dono, moeda padrão, intervalos de rodada, dunning), `Hooks`.
- [x] `CHANGELOG.md`.

Notas:
- Os requires internos ficaram em `v2.4.0`, a versão atual do monorepo, e não na `v2.3.0` prevista no plano.
- As entidades do domínio (`billing/domain/{money,types}.go`) entram aqui porque os contratos as usam; as regras
  ficam na B1.
- O ADR registra mais três decisões além de D1–D7:
  - cobrança no fim do período, como no pgharbor;
  - eventos por outbox;
  - barreiras contra cobrança dupla.

## Conclusão

- Status: ✅
- Commit: (este commit)
