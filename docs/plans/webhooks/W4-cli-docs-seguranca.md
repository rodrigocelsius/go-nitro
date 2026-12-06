# W4 — CLI, docs e segurança

- [ ] `nitrogen install webhooks`: `WEBHOOKS_SECRET` (só no `.env`), config, `internal/webhooks/setup.go` (store SQL se houver banco), catálogo de exemplo, `Mount` + `Start` no `main`; e2e `new → install postgresql → install webhooks → build/vet/test`; `nitrogen routes`/`openapi` reconhecem `Mount`.
- [ ] Ligação gerada com o identity quando instalado: eventos de conta opcionais no catálogo.
- [ ] Assinatura assimétrica Ed25519 (`v1a`) opcional.
- [ ] Exemplo `examples/v1/webhooks` (publicador + receptor verificando).
- [ ] Guias `docs/guide/webhooks.md` + `docs/pt/guide/webhooks.md` (com checklist OWASP Webhook Security e o teste de cada item); AGENTS/AI/PLAYBOOK.
- [ ] Testes de segurança do módulo: SSRF completo, replay, IDOR, concorrência (`-race -count=20`), fuzz (assinatura, cabeçalhos, URL), `govulncheck`.

## Conclusão

- Status: ⬜
- Commit: —
