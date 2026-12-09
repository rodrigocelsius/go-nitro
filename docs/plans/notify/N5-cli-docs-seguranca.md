# N5 — CLI, docs e segurança

- [x] `nitrogen install notify` (env, setup com store SQL se houver banco, templates de exemplo, `Mount` + `Start`, ponte com identity se instalado) e `nitrogen make:notification <tipo> --mail --inapp …`; e2e até `go test`; `routes`/`openapi` reconhecem `Mount`.
- [x] Exemplo `examples/v1/notify` (feed + e-mail + preferências).
- [x] Guias `docs/guide/notify.md` + `docs/pt/guide/notify.md`; AGENTS/AI/PLAYBOOK.
- [x] Testes de segurança do módulo: XSS (feed, e-mail), CRLF, IDOR no feed/preferências/SSE, descadastro forjado, SSRF no chat/Web Push, limites (SSE, envio), concorrência (`-race -count=20`), fuzz (templates com dados arbitrários, token de descadastro), `govulncheck`.

Notas:
- O `install notify` gera `internal/notify` (`types.go` com marcador para o `make:notification`, `templates/`
  embutidos, `setup.go`). Com identity, monta `/notifications` com `authz` e entrega os e-mails do identity como
  o tipo obrigatório `auth.message`. Por P2 a ponte fica no código gerado (`notify.AuthMailer`, ligação tardia por
  `atomic.Pointer`), não nos módulos.
- Os streams fecham no SIGINT/SIGTERM por `signal.NotifyContext`: o `OnShutdown` do app roda depois que o
  servidor para, e o desligamento esperaria os streams abertos.
- `notify.Config` ganhou `MailURL`/`MailFrom` (`SMTP_URL`/`SMTP_FROM`, as mesmas do identity) e `MailSender()`.
- `mail.ParseURL` não cita mais a URL (com a senha) nos erros. O token de descadastro decodifica a assinatura em
  base64 estrita, e o fuzz exige token canônico.
- O exemplo cobre de ponta a ponta: cadastro, e-mail de verificação entregue pelo notify, link verificado, login,
  stream SSE e preferências. O e2e do CLI compila e testa o app gerado, com e sem banco e identity.
- Segurança: `security_test.go` cobre escape em e-mail e páginas de descadastro, CRLF, tokens forjados, tipos
  obrigatórios e limites de envio, e traz os fuzzers `FuzzTemplateData` e `FuzzUnsubscribeToken`. O
  `chat_test.go` ganhou casos de SSRF: metadados de nuvem, `[::1]`, `user@host` e `file://`. IDOR no feed,
  preferências e SSE já estava coberto em `http_test.go`.
- Todos os submódulos passam com `-race -count=20` (sqlstore no Postgres). O `govulncheck` aponta só o
  GO-2026-6859, que é da toolchain local.

## Conclusão

- Status: ✅
- Commits: `644a011`, `24e185e`, `0099d88`
