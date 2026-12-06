# F5 — CLI, exemplo e documentação

## Entregas

- [ ] `nitrogen install identity`: variáveis `IDENTITY_*`/`SMTP_URL` nos `.env*`, campos de config, wiring em `main` (`identity.New` + `Mount` + `SetDefaultResourceMiddleware`), arquivo de papéis/permissões de exemplo e migrations.
- [ ] Teste e2e da CLI: `new` → `install postgresql` → `install identity` → `go build/vet/test` do app gerado.
- [ ] `nitrogen openapi` reconhece as rotas de `Mount`.
- [ ] Exemplo `examples/v1/identity` (memória por padrão, SQLite opcional) com papéis, política de dono e testes.
- [ ] Guias `docs/guide/identity.md` e `docs/guide/authorization.md` (+ `docs/pt`), checklist ASVS com o teste que cobre cada item.
- [ ] `AGENTS.md`, `AI.md`, `docs/ai/PLAYBOOK*.md`, `docs/guide/authentication.md` e `README.md` apontam para `identity` como caminho padrão de apps com usuários.
- [ ] `CHANGELOG.md` (seção Unreleased).

## Conclusão

- Status: ⬜
- Commit: —
