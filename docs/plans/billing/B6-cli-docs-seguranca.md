# B6 — CLI, docs e segurança

- [ ] `nitrogen install billing [--provider manual|stripe|asaas|mercadopago]`: env, setup com store SQL, catálogo de exemplo, `Mount`/`MountAdmin`/`Start`, ligação com notify (e-mails de fatura, falha, fim de teste) e webhooks quando instalados; e2e até `go test`; `routes`/`openapi`.
- [ ] Exemplo `examples/v1/billing` (planos free/pro, entitlements, provedor manual).
- [ ] Guias `docs/guide/billing.md` + `docs/pt/guide/billing.md`; AGENTS/AI/PLAYBOOK.
- [ ] Testes de segurança do módulo: webhook forjado/repetido/valor divergente por provedor, cobrança dupla concorrente, IDOR, brute force de cupom, overflow, uso negativo, escalada no admin, fuzz (fatura, parsing de webhooks), `govulncheck`.

## Conclusão

- Status: ⬜
- Commit: —
