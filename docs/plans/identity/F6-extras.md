# F6 — Extras

Cada extra é independente e tem seu próprio commit dentro da fase.

## F6.1 — Senhas vazadas (HIBP)

- [x] `identity.HIBP()` implementa o gancho `Breached` com k-anonymity (`api.pwnedpasswords.com/range/<5 hex>`, cabeçalho `Add-Padding`), timeout curto e falha aberta configurável.
- [x] Testes com servidor HTTP falso.

Notas: `IDENTITY_HIBP=true` liga com os padrões (timeout 2 s, 1 ocorrência, falha aberta). `HIBPFailClosed()`
devolve `ErrBreachCheckUnavailable` e a política recusa a senha com "tente de novo". Linhas de padding (contagem 0)
são ignoradas; resposta lida até 4 MB.

## F6.2 — Link mágico e código por e-mail

- [x] `POST {prefix}/login/email` (sempre 202) envia link (token 256 bits, 15 min) e código de 6 dígitos ligado ao mesmo desafio.
- [x] `POST {prefix}/login/email/verify` aceita `token` ou `{email, code}`; limite de 5 tentativas por desafio; `amr` = `email`.
- [x] Respeita MFA (link mágico não dispensa o segundo fator quando ativo).

Notas: desligado por padrão (`IDENTITY_EMAIL_LOGIN`; rotas só montadas quando ligado). Código guardado como
HMAC(chave derivada, conta:código) com propósito `email_code`; códigos antigos são apagados (não só marcados) para
um código repetido não colidir com o índice único. Usar link ou código apaga o outro; 5 erros apagam o código e
devolvem 429 até um novo e-mail (contador por endereço, inclusive desconhecido). O desafio de MFA guarda o primeiro
fator (`f`), então o `amr` fica `["email","otp"]`. Conta não verificada: o resgate verifica o e-mail e apaga a senha
do cadastro (defesa contra pré-sequestro). `loginKind` extraído do `hLogin` para aplicar a mesma regra de CSRF de
login. Testes em memória, HTTP, SQLite e Postgres (20 rodadas sem colisão), concorrência (16 resgates do mesmo link
→ 1 sessão).

## F6.3 — Login social (OAuth2/OIDC)

- [x] `GET {prefix}/oauth/:provider` e `/callback` reaproveitando `nitro.GoogleOAuth` / `GitHubOAuth` / `NewOAuthProvider`; `state` + PKCE em cookie HttpOnly.
- [x] Tabela `auth_identities` (provider, subject) ligada à conta; vínculo a conta existente só com e-mail verificado pelo provedor; `GET/DELETE {prefix}/identities`.
- [x] Redirecionamento final apenas para origens confiáveis.

Notas: `WithOAuth(...)` liga as rotas. O cookie de estado (`__Host-nitro_oauth`, 10 min) é selado com AES-GCM e
leva `state`, verificador PKCE, destino, modo e conta a vincular; qualquer callback o apaga. Dois modos: cookie
(sessão gravada no callback) e token (`#login_code=` + `POST /oauth/exchange` com o `code_verifier` do cliente,
PKCE entre o app e a API). MFA respeitado (`#mfa_challenge=`, `amr` `["fed","otp"]`). Conta não verificada com o
mesmo e-mail perde a senha do cadastro, como no login por e-mail. Vincular e desvincular exigem sudo; e-mail de
alerta a cada vínculo; `LAST_SIGN_IN_METHOD` protege a última forma de entrar. Store ganhou 4 métodos e a
migration `00002_identities.sql`; suíte de conformidade cobre memória, SQLite e Postgres. Achado no caminho:
`c.Param`/`c.Query` do fasthttp reutilizam o buffer — valores guardados agora são clonados (`param`/`query`).
Testes contra um servidor OAuth falso que confere PKCE: CSRF de login, `state` errado/expirado/repetido, PKCE
adulterado, e-mail não verificado, open redirect (7 variações), modo token, MFA, vínculo, desvínculo e cadastro
desligado.

## F6.4 — Passkeys (WebAuthn)

- [x] Submódulo `identity/passkey` (go-webauthn): registro e login, cerimônias de uso único, `auth_passkeys`.
- [x] Rotas `{prefix}/passkeys*` e `{prefix}/login/passkey/*`; `amr` = `passkey` (conta como MFA).

Notas: o núcleo define a interface `identity.WebAuthn` (sem dependência nova) e guarda credenciais e cerimônias;
`identity/passkey` a implementa com go-webauthn v0.18.2 (`passkey.FromIdentity(cfg)` tira o RP ID do host do
`AppURL` e as origens dele + `TrustedOrigins`). Ligado com `WithPasskeys(...)`; rotas só montadas assim. Login
sem e-mail (credencial detectável, sem allow list), UV obrigatória, sem atestação; `amr` = `["hwk"]` (valor RFC
8176 já reconhecido por `authz.MFA`), então não há etapa de TOTP. Cerimônias na tabela `auth_challenges` (segredo
de 256 bits, só o SHA-256 guardado, 5 min, consumidas por DELETE condicional: uma vence; falha também gasta) — a
de cadastro fica presa à conta e à sessão que a começou. Cadastro exige sudo, alerta por e-mail, máximo 20 por
conta, `excludeCredentials` com as existentes; contador que não cresce (clone) recusa o login. Remover exige sudo
e respeita `LAST_SIGN_IN_METHOD` (regra agora compartilhada com o desvínculo OAuth, que passa a contar passkeys).
Store ganhou 7 métodos e a migration `00003_passkeys.sql`; suíte de conformidade cobre memória, SQLite e
Postgres. Testes do núcleo com WebAuthn falso (uso único, concorrência com 16 tentativas → 1 sessão, expiração,
troca de propósito, vínculo à sessão, sudo, limite, contador, conta desativada/não verificada, último método) e
do submódulo com autenticador em software P-256 real (origem de phishing, RP ID errado, sem UV/UP, BE trocado,
chave forjada, assinatura adulterada, desafio de outra cerimônia, replay, clone, atestação inválida, HTTP).

## F6.5 — Organizações e API keys

- [ ] Organizações = tenants: criar, renomear, listar as minhas; membros com papel; convites por e-mail (token de uso único) com cadastro ou aceite.
- [ ] API keys por organização com permissões (escopos), prefixo `nk_`, hash, dica, expiração, revogação, `last_used_at`; aceitas no `Middleware()` como bearer.
- [ ] Rotas `{prefix}/orgs*` protegidas por `authz` (`orgs.manage`, `members.manage`, `api_keys.manage`).

## F6.6 — Casbin

- [ ] Submódulo `identity/authz/casbinauthz`: `Authorizer` sobre um `casbin.IEnforcer` (sujeito = papéis + id, objeto = recurso, ação), com exemplo de modelo RBAC com domínios (tenant).

## Conclusão

- Status: ⬜
- Commits: —
