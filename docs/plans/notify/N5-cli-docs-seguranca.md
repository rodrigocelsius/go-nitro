# N5 — CLI, docs e segurança

- [x] `nitrogen install notify` (env, setup com store SQL se houver banco, templates de exemplo, `Mount` + `Start`, ponte com identity se instalado) e `nitrogen make:notification <tipo> --mail --inapp …`; e2e até `go test`; `routes`/`openapi` reconhecem `Mount`.
- [x] Exemplo `examples/v1/notify` (feed + e-mail + preferências).
- [ ] Guias `docs/guide/notify.md` + `docs/pt/guide/notify.md`; AGENTS/AI/PLAYBOOK.
- [ ] Testes de segurança do módulo: XSS (feed, e-mail), CRLF, IDOR no feed/preferências/SSE, descadastro forjado, SSRF no chat/Web Push, limites (SSE, envio), concorrência (`-race -count=20`), fuzz (templates com dados arbitrários, token de descadastro), `govulncheck`.

## Conclusão

- Status: ⬜
- Commit: —
