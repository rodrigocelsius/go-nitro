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

- [x] Organizações = tenants: criar, renomear, listar as minhas; membros com papel; convites por e-mail (token de uso único) com cadastro ou aceite.
- [x] API keys por organização com permissões (escopos), prefixo `nk_`, hash, dica, expiração, revogação, `last_used_at`; aceitas no `Middleware()` como bearer.
- [x] Rotas `{prefix}/orgs*` protegidas por `authz` (`orgs.manage`, `members.manage`, `api_keys.manage`).

Notas (F6.5): `identity.WithOrganizations("owner")` exige `WithAuthorizer`, as permissões de
`identity.OrgResources()` declaradas e o papel de dono concedendo as três (o `New` falha caso contrário). A
organização é um tenant: membros são atribuições de papel com `tenant_id` = id da organização, então troca de
tenant, `authz` e `c.TenantID()` não mudaram. Quem não é membro recebe `404` (não `403`) para não revelar ids;
criação limitada a 10/h por conta. Convites: segredo de 256 bits (só o SHA-256), 7 dias
(`IDENTITY_INVITATION_TTL`), um novo convite substitui o pendente do mesmo endereço, máximo 100 pendentes, e-mail
sujeito ao limite por endereço; aceite exige sessão com o endereço convidado verificado, ou cadastro pelo convite
(conta já verificada, hook `OnRegister`); o aceite é um UPDATE condicional (uma vence). Sem escalada: convidar,
dar papel ou remover membro exige cobrir as permissões do papel (`Covers`); o último dono não sai, não perde o
papel nem exclui a conta (`LAST_OWNER`). API keys: `nk_` + 256 bits, só hash e 4 últimos caracteres, permissões
declaradas ou curinga de recurso que quem cria tem (nunca `*`), criação com sudo, máximo 100 ativas, expiração
opcional, `last_used_at` no máximo 1×/min, cache com o TTL de sessão (revogação limpa o cache local). No
`Middleware()` a chave vira `Principal{Kind: api_key}` sem usuário e um sujeito `authz` só com as permissões dela
(`authz.PermissionSubject`); as rotas da conta e o admin usam um middleware só-sessão (`403 SESSION_REQUIRED`).
Store ganhou 14 métodos e a migration `00004_orgs.sql`; suíte de conformidade (memória, SQLite, Postgres) cobre
organizações, convites (substituição, aceite concorrente) e chaves; testes de serviço e HTTP cobrem ciclo de vida,
escalada, convites expirados/substituídos/revogados, limite, chaves em rotas da aplicação, sudo e expiração.

## F6.6 — Casbin

- [x] Submódulo `identity/authz/casbinauthz`: `Authorizer` sobre um `casbin.IEnforcer` (sujeito = papéis + id, objeto = recurso, ação), com exemplo de modelo RBAC com domínios (tenant).

Notas (F6.6): implementado como `authz.Engine` (o ponto de extensão que já existia), então middlewares,
`ResourceGuard`, `Authorize` e o identity não mudaram. `DefaultModel` = RBAC com domínios (`*` no domínio/ação,
`keyMatch` no objeto, `g` com herança por tenant); `NewEnforcer(adapter)` devolve um `SyncedEnforcer`; `Validate`
recusa política com `obj.act` exato não declarado (o mesmo "falha no boot" do `authz.New`). Sujeitos com
permissões explícitas (API keys) não passam pelo Casbin, para uma política nunca ampliar uma chave; bypass continua
antes do motor; erro do enforcer é erro (não permite). Casbin v2.135.0 fica só no `go.mod` do submódulo. Testes:
papéis, tenant, `*`, política por conta, herança por domínio, bypass, chave, modelo próprio com dono via `obj`,
requisição incompatível, `Validate`, políticas mudando com 7 leitores concorrentes (race).

## Conclusão

- Status: ✅
- Commits: F6.1 `3371eda`, F6.2 `bd9bc4e`, F6.3 `2bfd3c1`, F6.4 `7649631`, F6.5 `060dbc1`, F6.6 (este commit)
