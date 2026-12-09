# W4 — CLI, docs e segurança

- [x] `nitrogen install webhooks`: `WEBHOOKS_SECRET` (só no `.env`), config, `internal/webhooks/setup.go` (store SQL se houver banco), catálogo de exemplo, `Mount` + `Start` no `main`; e2e `new → install postgresql → install webhooks → build/vet/test`; `nitrogen routes`/`openapi` reconhecem `Mount`.
- [x] Ligação gerada com o identity quando instalado: eventos de conta opcionais no catálogo.
- [x] Assinatura assimétrica Ed25519 (`v1a`) opcional.
- [x] Exemplo `examples/v1/webhooks` (publicador + receptor verificando).
- [x] Guias `docs/guide/webhooks.md` + `docs/pt/guide/webhooks.md` (com checklist OWASP Webhook Security e o teste de cada item); AGENTS/AI/PLAYBOOK.
- [x] Testes de segurança do módulo: SSRF completo, replay, IDOR, concorrência (`-race -count=20`), fuzz (assinatura, cabeçalhos, URL), `govulncheck`.

Notas:

- **Desacoplamento (decisão P2).** Na W3 o `Mount` usava `identity/authz` por padrão, o que fazia o `webhooks`
  importar o identity e arrastar as dependências dele (o e2e do install precisou de `replace` do identity só por
  isso). Agora `Mount` exige `TenantOf` + `AuthorizeWith` e entra em pânico sem eles (nenhuma API fica sem guarda);
  o `webhooks.Resource` saiu (as constantes `PermRead`/`PermManage` ficam). A ligação com o identity é gerada pelo
  `nitrogen install webhooks` (`authz.From` → tenant, `authz.Authorize` → permissão, `authz.Resource("webhooks",
  "read", "manage")` em `internal/auth/roles.go`), como manda a P2. Os testes HTTP usam
  `webhookstest.Serve`/`NewClient` em vez do `identitytest`.
- **Install.** Sem identity o `Setup` não monta a API (comentário explica); com identity, `main` passa a guardar o
  retorno (`id := auth.SetupIdentity(...)`) e chama `webhooks.Setup(app, cfg[, db], id.Middleware())`. A ordem
  recomendada é banco → identity → webhooks. Eventos de conta: o catálogo gerado traz, comentado, o encaminhamento
  pelo `identity.Hooks.OnEvent` (o identity é criado antes dos webhooks; ligar de verdade fica com o app).
- **Rotas.** `nitrogen routes`/`openapi` expandem `x.Mount(app, "/p")` quando `x` vem de `webhooks.New` ou é
  `*webhooks.Webhooks` no arquivo (aceita import com alias); senão cai na regra do identity.
  `TestWebhooksRouteTable` mantém a tabela igual a `webhooks/http.go`.
- **Ed25519 (`v1a`).** `WEBHOOKS_SIGNING_KEY` (`whsk_…`) acrescenta a assinatura assimétrica ao lado das HMAC;
  `wh.PublicKey()` e `GET /event-types` mostram a `whpk_…`; `VerifyStandardKey` na entrada.
- **Segurança.** Fuzz novos: `FuzzValidateURL`, `FuzzVerifyEd25519`, `FuzzCursor` (mais `FuzzVerify` e `FuzzIsPublic`
  da W1), 15–20 s cada, sem achados. `-race -count=20`: núcleo verde; sqlstore teve **uma** falha na primeira
  rodada de 20 (saída não capturada) e não reproduziu em mais 130 rodadas (30 completas, 40 só Postgres, 60 só
  SQLite) — registrado para a fase S. `govulncheck`: só GO-2026-6859 (`net/http` do Go 1.26.10 local; corrigido
  no 1.26.11).

## Conclusão

- Status: ✅
- Commit: (este commit)
