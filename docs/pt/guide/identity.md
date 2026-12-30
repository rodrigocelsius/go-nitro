# Identity (`identity`)

**Idioma:** [Português](identity.md) · [English](../../guide/identity.md)

Contas, sessões, MFA e papéis para apps go-nitro: cadastro, verificação de e-mail, login e logout, recuperação e
troca de senha, troca de e-mail, reautenticação ("sudo"), sessões por dispositivo, TOTP com códigos de recuperação
e papéis/permissões/políticas. É headless (só JSON), montado com uma chamada e seguro por padrão.
Exemplo: [`examples/modules/identity`](../../../examples/modules/identity/). Autorização: [authorization.md](authorization.md).

Use em qualquer app com usuários próprios. `nitro.NewAuth` ([authentication.md](authentication.md)) continua para
setups mínimos de JWT, e Keycloak/OIDC para um provedor de identidade externo.

## Instalação

```bash
nitrogen new shop --module github.com/acme/shop
nitrogen install postgresql   # ou sqlite; sem banco, as contas ficam em memória
nitrogen install identity
```

O `install identity` acrescenta `IDENTITY_SECRET` (aleatório, só no `.env`), `IDENTITY_APP_URL` e `SMTP_URL` aos
arquivos de env, um campo `Identity identity.Config` no config, `internal/auth/identity.go` (setup) e
`internal/auth/roles.go` (catálogo de exemplo), e chama `auth.SetupIdentity` no `cmd/server/main.go` antes das
rotas. Com engine SQL, as tabelas `auth_*` são criadas no boot (idempotente). Instale o banco antes; para levar um
app de memória para SQL depois, apague `internal/auth/identity.go` e rode `install identity` de novo.

## Wiring

```go
az := authz.MustNew(Perms, Roles)               // veja authorization.md
id, err := identity.New(cfg.Identity,           // nitro.ConfigOf lê IDENTITY_*
    identity.WithStore(sqlstore.New(db)),       // padrão: memória
    identity.WithAuthorizer(az),
    identity.WithHooks(identity.Hooks{OnRegister: createProfile}),
)
if err := sqlstore.Migrate(ctx, db); err != nil { … } // tabelas auth_*

id.Mount(app, "/auth")                          // rotas abaixo
id.MountAdmin(app, "/admin", "users.manage")    // opcional
app.SetDefaultResourceMiddleware(id.Middleware()) // todo Resource exige sessão
```

- `id.Middleware()` aceita o cookie de sessão ou `Authorization: Bearer`. Preenche `c.Claims()` (então
  `c.UserID()`, `nitro.RequireRole` e `authz` funcionam) e `identity.PrincipalFrom(c)`.
- `Resource` com `Public: true` pula o middleware padrão.
- Outros serviços verificam os access tokens com `identity.NewVerifier` e o JWKS em `/.well-known/jwks.json`
  (EdDSA, o padrão).

## Configuração

Todo valor zero é o padrão seguro: `identity.Config{Secret: s}` é uma configuração de produção completa.

| Variável | Padrão | Significado |
|----------|--------|-------------|
| `IDENTITY_SECRET` | — (obrigatório, ≥ 32 bytes) | Segredo mestre: chave de assinatura, hash de tokens, cifra do TOTP. Trocá-lo desloga todos e invalida os segredos TOTP, a menos que o antigo vá para `IDENTITY_PREVIOUS_SECRETS`. |
| `IDENTITY_PREVIOUS_SECRETS` | — | Segredos que o `IDENTITY_SECRET` substituiu: ainda aceitos, nunca usados em nada novo. Para trocar: ponha o antigo aqui, chame `id.ResealMFA(ctx, accountID)` para cada conta, espere `IDENTITY_ACCESS_TTL` e então remova. Códigos de recuperação feitos com um segredo removido deixam de valer. |
| `IDENTITY_APP_URL` | — | URL do front-end, base dos links de e-mail. |
| `IDENTITY_APP_NAME` | issuer | Nome do produto nos e-mails e nos apps autenticadores. |
| `IDENTITY_ISSUER` / `IDENTITY_AUDIENCE` | `nitro-identity` | `iss` / `aud` do JWT. |
| `IDENTITY_SIGNING_ALG` | `EdDSA` | Ou `HS256` para um serviço só. |
| `IDENTITY_ACCESS_TTL` | `15m` | Validade do access token. |
| `IDENTITY_SESSION_IDLE` / `_ABSOLUTE` | `168h` / `720h` | Limites da sessão (`IDENTITY_REMEMBER_*`: `720h` / `2160h` com "lembrar de mim"). |
| `IDENTITY_SUDO_TTL` | `10m` | Quanto tempo uma confirmação de senha libera ações sensíveis. |
| `IDENTITY_SKIP_EMAIL_VERIFICATION` | `false` | Deixa contas não verificadas entrarem (apps internos). |
| `IDENTITY_TRUSTED_ORIGINS` | — | Origens que podem escrever com o cookie (SPA em outro subdomínio). |
| `IDENTITY_NATIVE_REDIRECTS` | — | Destinos de apps nativos no OAuth em modo token (RFC 8252): `com.example.app:/oauth`, `http://127.0.0.1` (desktop, qualquer porta). |
| `IDENTITY_IP_RATE_LIMIT` | `30` por `1m` | Requisições por IP às rotas públicas. |
| `IDENTITY_LOGIN_MAX_FAILURES` | `10` por `15m` | Senhas erradas por conta antes do `429`. |
| `IDENTITY_MFA_MAX_FAILURES` | `5` | Códigos errados por conta por janela de login. |
| `IDENTITY_MFA_REQUIRED_ROLES` | — | Papéis que só valem depois de um segundo fator. |
| `IDENTITY_PASSWORD_MIN` / `_MAX` | `12` / `128` | Tamanho em caracteres; senhas comuns são recusadas. |
| `IDENTITY_HIBP` | `false` | Recusa senhas encontradas no Have I Been Pwned (k-anonymity: só 5 caracteres hex do SHA-1 saem do servidor; falha aberta). `identity.HIBP(…)` para opções. |
| `IDENTITY_EMAIL_LOGIN` | `false` | Login sem senha por e-mail (link ou código de 6 dígitos, válidos por `IDENTITY_EMAIL_LOGIN_TTL` = `15m`). |
| `IDENTITY_OAUTH_DISABLE_SIGNUP` | `false` | Login OAuth só para contas que já existem (`WithOAuth`). |
| `IDENTITY_AUDIT` | `false` | Grava todo evento e serve `GET /auth/me/activity`. |
| `IDENTITY_LOCALE` | `en` | Idioma dos e-mails: `en` ou `pt-BR`. |
| `SMTP_URL`, `SMTP_FROM` | — | `smtp://user:pass@host:587` (STARTTLS) ou `smtps://…:465`. Sem ele, os e-mails vão para o log. |
| `IDENTITY_DEVELOPMENT` | a partir de `NITRO_ENV` | Cookie sem `Secure`/`__Host-` para `http://localhost`. |

## Rotas

As rotas públicas são limitadas por IP. As autenticadas aceitam o cookie ou um bearer token; escritas com cookie
precisam vir da mesma origem (ou de `TrustedOrigins`).

| Rota | Corpo | Resposta |
|------|-------|----------|
| `POST /register` | `email`, `password`, `name` | sempre `202` (sem enumeração de contas) |
| `POST /verify-email` · `/verify-email/resend` | `token` · `email` | `200` · `202` |
| `POST /login` | `email`, `password`, `remember`, `mode` (`cookie`/`token`) | `200` credenciais, ou `401 MFA_REQUIRED` com um `challenge` |
| `POST /login/mfa` | `challenge`, `code` (TOTP ou código de recuperação) | `200` credenciais |
| `POST /login/email` · `/login/email/verify` | `email` · `token` ou `email` + `code`, `remember`, `mode` | `202` sempre · `200` credenciais ou `401 MFA_REQUIRED` (`IDENTITY_EMAIL_LOGIN`) |
| `POST /refresh` | `refresh_token` | `200` novo par (rotação) |
| `POST /logout` · `/logout-all` | — · `keep_current` | `204` · `{"revoked": n}` |
| `POST /password/forgot` · `/password/reset` | `email` · `token`, `password` | `202` · `200` (encerra todas as sessões) |
| `POST /password/change` | `current_password`, `new_password` | `200` credenciais novas (as outras sessões acabam) |
| `POST /confirm-password` | `password` | `200` com `sudo_until` |
| `POST /email/change` · `/email/confirm` | `email` (sudo) · `token` | `202` · `200` |
| `GET` · `PATCH` · `DELETE /me` | — · `name` · `email` (sudo, confirma o endereço) | conta, sessão, papéis, `permissions` |
| `GET /me/activity` | `?limit=` | eventos recentes (`IDENTITY_AUDIT`) |
| `GET /sessions` · `DELETE /sessions/:id` | — | lista de dispositivos · revoga um |
| `POST /tenant` | `tenant_id` | troca o tenant ativo ([authorization.md](authorization.md)) |
| `GET /mfa` | — | `totp`, `enabled_at`, `recovery_codes_left` |
| `POST /mfa/totp` · `/mfa/totp/confirm` | — (sudo) · `setup_token`, `code` | segredo + URI `otpauth://` · 10 códigos de recuperação |
| `DELETE /mfa/totp` · `POST /mfa/recovery-codes` | `code` (sudo) | desliga o TOTP · novos códigos |
| `GET /oauth/:provider` · `/oauth/:provider/callback` (`POST` nos provedores form_post: Apple) | `?redirect=`, `mode`, `remember`, `code_challenge` · `code`, `state` do provedor | `302` para o provedor · `303` para o app (`WithOAuth`) |
| `POST /oauth/exchange` | `login_code`, `code_verifier` | `200` credenciais (modo token) |
| `POST /oauth/:provider/link` · `GET /identities` · `DELETE /identities/:id` | `redirect` (sudo) · — · — (sudo) | `{"url"}` · provedores vinculados · `204` |
| `POST /login/passkey/begin` · `/login/passkey/finish` | — · `ceremony`, `credential`, `remember`, `mode` | `{"ceremony", "options"}` · `200` credenciais (`WithPasskeys`) |
| `GET /passkeys` · `POST /passkeys/begin` · `POST /passkeys` · `DELETE /passkeys/:id` | — · — (sudo) · `ceremony`, `credential`, `name` · — (sudo) | passkeys · `{"ceremony", "options"}` · `201` · `204` |
| `POST /orgs` · `GET /orgs` · `GET`/`PATCH /orgs/:org` | `name` | organização · as minhas · uma (`WithOrganizations`) |
| `GET /orgs/:org/members` · `DELETE /orgs/:org/members/:account` | — | membros com papéis · remove (ou sai) |
| `POST /orgs/:org/members/:account/roles` · `DELETE …/roles/:role` | `role` (sudo para adicionar) | `204` |
| `GET`/`POST /orgs/:org/invitations` · `DELETE …/invitations/:id` | `email`, `role` (sudo) | pendentes · `201` · `204` |
| `GET`/`POST /orgs/:org/api-keys` · `DELETE …/api-keys/:id` | `name`, `permissions`, `expires_at` (sudo) | chaves · `201` com `secret` (uma vez) · `204` |
| `POST /invitations/info` · `/invitations/register` · `/invitations/accept` | `token` · `token`, `name`, `password` · `token` | organização, e-mail, papel · `201` conta · `200` organização |
| `GET /.well-known/jwks.json` | — | chaves públicas (EdDSA) |

Credenciais: `{"account", "session"}` e, no modo token, `access_token`, `refresh_token`, `token_type`,
`expires_in`. No modo cookie a sessão vai num cookie `HttpOnly`, `SameSite=Lax`, `__Host-`. Sem `mode`,
navegadores (que mandam `Sec-Fetch-Site`) recebem o cookie e os demais clientes, os tokens.

Os erros usam o JSON de erro do framework com um `code`: `INVALID_CREDENTIALS`, `EMAIL_NOT_VERIFIED`,
`TOO_MANY_ATTEMPTS` (com `Retry-After`), `TOKEN_INVALID`, `WEAK_PASSWORD`, `REAUTH_REQUIRED`, `SESSION_REVOKED`,
`UNAUTHENTICATED`, `CROSS_ORIGIN_REJECTED`, `MFA_REQUIRED`, `MFA_INVALID_CODE`, `MFA_ALREADY_ENABLED`,
`MFA_NOT_ENABLED`, `EMAIL_TAKEN`, `INVALID_INPUT`, `LAST_SIGN_IN_METHOD`, `PASSKEY_INVALID`, `PASSKEY_EXISTS`,
`PASSKEY_LIMIT`, `LAST_OWNER`, `ALREADY_MEMBER`, `INVITATION_EMAIL_MISMATCH`, `INVITATION_LIMIT`, `API_KEY_LIMIT`,
`SESSION_REQUIRED`.

## Sessões

- Uma tabela para os dois tipos: lista de dispositivos, logout e revogação funcionam igual para cookie e token.
- O refresh token gira a cada uso. Apresentar um antigo depois de `IDENTITY_REFRESH_REUSE_GRACE` (10 s) revoga a
  sessão (evento `refresh_reused`): um token roubado para de funcionar para todos.
- Uma sessão revogada derruba o bearer token em até `IDENTITY_SESSION_CACHE_TTL` (15 s) nas outras réplicas, e na
  hora na réplica que revogou.
- Ações sensíveis (troca de e-mail, exclusão da conta, MFA) exigem a senha confirmada nos últimos
  `IDENTITY_SUDO_TTL`, ou um login recente: senão `403 REAUTH_REQUIRED`.
- Reset de senha, desativação da conta e reuso de refresh encerram todas as sessões. A troca de senha também, e
  dá uma nova ao dispositivo atual; ligar ou desligar o MFA encerra as outras sessões.

## Login por e-mail

Com `IDENTITY_EMAIL_LOGIN=true`, `POST /auth/login/email {"email"}` sempre responde `202` e, para uma conta ativa,
envia um e-mail com um link (`{AppURL}/login/email?token=…`, token de 256 bits) e um código de 6 dígitos do mesmo
desafio, válidos por 15 minutos. O front-end chama `POST /auth/login/email/verify` com `{"token"}` do link, ou
`{"email", "code"}` quando o usuário digita o código.

- Link e código valem uma vez; usar um anula o outro, e um novo e-mail anula o par anterior.
- Cinco códigos errados para um endereço anulam o código (`429` até um novo e-mail); endereços desconhecidos contam
  do mesmo jeito.
- O `amr` da sessão é `["email"]`. Com MFA ativo, a resposta é `401 MFA_REQUIRED` e o `/login/mfa` conclui com
  `["email","otp"]`.
- Usá-lo numa conta não verificada verifica o endereço e **remove a senha** digitada no cadastro: ninguém tinha
  provado o endereço, então ela pode ser de um atacante (pré-sequestro de conta). O dono define uma senha pelo
  `/password/forgot`.

## Login social (OAuth2/OIDC)

```go
id, _ := identity.New(cfg.Identity, identity.WithOAuth(
    nitro.GoogleOAuth(nitro.OAuthConfig{ClientID: …, ClientSecret: …, RedirectURL: "https://api.example.com/auth/oauth/google/callback"}),
    nitro.GitHubOAuth(…),
    nitro.MicrosoftOAuth(…), // Entra ID e contas pessoais (tenant "common")
    apple,                   // apple, err := nitro.AppleOAuth(nitro.AppleOAuthConfig{…})
    // ou nitro.NewOAuthProvider para qualquer provedor com endpoint de user-info
))
```

| Provedor | Observações |
|----------|-------------|
| Google | User-info OIDC; `verified_email` decide a vinculação por e-mail. PKCE. |
| GitHub | `user:email`; o endereço verificado público ou principal. PKCE. |
| Microsoft | O usuário vem do ID token, conferido contra o JWKS da Microsoft (RS256), o client id, a expiração e o emissor `login.microsoftonline.com/{tid}/v2.0`. O Entra deixa o admin do diretório pôr qualquer e-mail num usuário, então ele só conta como verificado em contas pessoais ou com o claim opcional `xms_edov` (adicione no registro do app); sem isso, a conta é vinculada a partir de uma sessão já logada (fecha o sequestro "nOAuth"). Para um só diretório, use `Endpoints.AuthURL`/`TokenURL` com `…/{tenant}/oauth2/v2.0/…`. PKCE. |
| Apple | `nitro.AppleOAuthConfig{ClientID: <Services ID>, TeamID, KeyID, PrivateKey: <PEM do .p8>, RedirectURL}`. A Apple faz POST no callback (`response_mode=form_post`): o identity serve `POST /auth/oauth/apple/callback` e envia o cookie de estado desse provedor com `SameSite=None; Secure`. O client secret é um JWT ES256 gerado a cada troca; o ID token é conferido contra o JWKS da Apple. A Apple verifica todo endereço, inclusive os de relay privado. Só HTTPS (sem callback http local). |

1. O botão de login aponta para `GET /auth/oauth/google?redirect=/dashboard`. A resposta grava um cookie HttpOnly
   curto com o `state` e o verificador PKCE (selados) e redireciona para o provedor.
2. O provedor chama `/auth/oauth/google/callback`. Sem o cookie do navegador que começou (CSRF de login), com
   outro `state` ou depois de 10 minutos, termina em `{AppURL}/login?error=oauth_state`.
3. Conta: um usuário do provedor já visto entra na conta dele. Senão, o provedor precisa dizer que o e-mail é
   verificado (`?error=email_not_verified` se não for): a conta com esse endereço é vinculada (uma não verificada
   é verificada e perde a senha não comprovada) ou uma nova é criada (`IDENTITY_OAUTH_DISABLE_SIGNUP` desliga).
   Todo vínculo manda um e-mail ao dono.
4. O modo cookie grava a sessão e redireciona para `redirect`. O modo token (`?mode=token&code_challenge=…`,
   para SPAs em outra origem e apps móveis) redireciona para `redirect#login_code=…`; o cliente chama
   `POST /auth/oauth/exchange {"login_code", "code_verifier"}` em até 2 minutos. Com MFA ativo, a URL de chegada
   traz `#mfa_challenge=…` para o `POST /auth/login/mfa`. Os segredos vão depois do `#`, então não chegam a log de
   servidor nem ao `Referer`.

**Apps nativos** (iOS, Android, desktop) abrem `GET /auth/oauth/{provedor}?mode=token&code_challenge=…&redirect=…` no
navegador do sistema (`ASWebAuthenticationSession`, Custom Tabs) e voltam por um Universal/App Link (URL HTTPS da
origem do app) ou por uma entrada de `IDENTITY_NATIVE_REDIRECTS` (`com.example.app:/oauth`, ou `http://127.0.0.1` em
qualquer porta); depois fazem `POST /auth/oauth/exchange` com o verificador. E-mail e senha, MFA, passkeys e refresh
(`mode: "token"`) funcionam igual, e cada sessão aparece em `GET /auth/sessions` para o usuário revogar.

`redirect` é um caminho do `IDENTITY_APP_URL` ou uma URL da origem dele ou de `IDENTITY_TRUSTED_ORIGINS` (ou, em modo token, um redirect nativo); qualquer
outra coisa é `422`. Erros chegam em `redirect?error=` (`oauth_denied`, `oauth_failed`, `email_not_verified`,
`account_disabled`, `identity_in_use`, `signup_disabled`). O `amr` da sessão é `["fed"]`.

Usuários logados vinculam outros provedores com `POST /auth/oauth/github/link {"redirect"}` (sudo; responde a URL a
abrir) e removem com `DELETE /auth/identities/:id` (sudo). Uma conta sem senha mantém o último vínculo ou a
última passkey (`409 LAST_SIGN_IN_METHOD`) a menos que o login por e-mail esteja ligado. Os vínculos ficam em
`auth_identities` (migration `00002`).

## Passkeys (WebAuthn)

O submódulo `identity/passkey` executa as cerimônias WebAuthn com
[go-webauthn](https://github.com/go-webauthn/webauthn), fora do `go.mod` do núcleo:

```go
import "github.com/rodrigocelsius/go-nitro/modules/identity/passkey/v3"

pk := passkey.MustNew(passkey.FromIdentity(cfg.Identity)) // RP ID = host do IDENTITY_APP_URL
id, _ := identity.New(cfg.Identity, identity.WithPasskeys(pk))
```

`FromIdentity` tira o RP ID do host do `IDENTITY_APP_URL` e as origens permitidas dele e de
`IDENTITY_TRUSTED_ORIGINS`; preencha `passkey.Config` à mão para usar um domínio pai (`example.com` também atende
`app.example.com`). Passkeys nunca mudam de RP ID, então escolha uma vez.

Adicionar uma passkey (com sessão, sudo):

```js
let r = await post("/auth/passkeys/begin")
const cred = await navigator.credentials.create({publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(r.options.publicKey)})
await post("/auth/passkeys", {ceremony: r.ceremony, credential: cred.toJSON(), name: "Meu notebook"})
```

Entrar (sem campo de e-mail; o navegador oferece as passkeys que guarda para o site):

```js
r = await post("/auth/login/passkey/begin")
const a = await navigator.credentials.get({publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(r.options.publicKey)})
await post("/auth/login/passkey/finish", {ceremony: r.ceremony, credential: a.toJSON()})
```

- Passkeys são credenciais detectáveis com verificação do usuário obrigatória (biometria ou PIN) e sem
  atestação. O `amr` da sessão é `["hwk"]`, que conta como dois fatores: não há etapa de TOTP e os papéis que
  exigem MFA valem.
- Cada cerimônia fica guardada no servidor (`auth_challenges`), dura 5 minutos e é usada uma vez, qualquer que
  seja o resultado; uma cerimônia de cadastro só termina na sessão que a começou.
- O navegador amarra cada resposta à origem e ao RP ID, então um site de phishing não consegue usá-la. Um contador
  de assinaturas que não cresce (chave de segurança clonada) recusa o login (`login_failed`,
  `passkey_clone_warning`). Passkeys sincronizadas mantêm o contador em zero.
- Até 20 passkeys por conta; cada uma adicionada manda um e-mail ao dono (`passkey_added`). Remover exige sudo e
  mantém a última forma de entrar. As passkeys ficam em `auth_passkeys` (migration `00003`).

## Organizações e API keys

```go
perms := authz.Define(append(identity.OrgResources(), authz.Resource("posts", "read", "write"))...)
az := authz.MustNew(perms, authz.Roles{
    "owner":  {"orgs.*", "members.*", "api_keys.*", "posts.*"},
    "admin":  {"members.manage", "posts.*"},
    "member": {"posts.read"},
})
id, _ := identity.New(cfg.Identity, identity.WithAuthorizer(az), identity.WithOrganizations("owner"))
```

Uma organização é um tenant: o id dela é o `tenant_id` dos papéis dos membros, então `POST /auth/tenant`, as
checagens do `authz` e `c.TenantID()` funcionam como em [authorization.md](authorization.md). O `New` falha se o
papel de dono não conceder `orgs.manage`, `members.manage` e `api_keys.manage`.

- **Criar:** qualquer conta logada (10 por hora) cria uma e vira dona. Os membros a veem em `GET /auth/orgs`; os
  demais recebem `404` para o id dela.
- **Convidar:** quem tem `members.manage` manda `{email, role}`; o e-mail leva `{AppURL}/invitations/accept?token=…`
  (uso único, 7 dias, `IDENTITY_INVITATION_TTL`; um novo convite ao endereço substitui o anterior). A página mostra
  `POST /auth/invitations/info` e depois `POST /auth/invitations/accept` (logado com o endereço convidado,
  verificado) ou `POST /auth/invitations/register {token, name, password}` (cria a conta, já verificada, e entra).
- **Papéis:** ninguém concede um papel com permissões que não tem, nem remove um membro que tem mais. O último dono
  não sai, não perde o papel e não exclui a conta (`409 LAST_OWNER`).
- **API keys:** `api_keys.manage` mais sudo cria chaves `nk_…` com parte das permissões de quem cria
  (`posts.read`, `posts.*`; nunca `*`), com expiração opcional. O segredo aparece uma vez; só ficam o SHA-256 e os
  4 últimos caracteres. `id.Middleware()` aceita `Authorization: Bearer nk_…`: a requisição recebe a organização
  como tenant, `identity.PrincipalFrom(c).APIKeyID`, nenhum id de usuário e um sujeito `authz` com exatamente as
  permissões da chave. As rotas da conta respondem `403 SESSION_REQUIRED` a chaves. A revogação chega às outras
  réplicas em até `IDENTITY_SESSION_CACHE_TTL`; `last_used_at` é gravado no máximo uma vez por minuto.

Tabelas `auth_orgs`, `auth_invitations` e `auth_api_keys` (migration `00004`); os membros são linhas de
`auth_role_assignments`.

## MFA (TOTP)

1. `POST /auth/mfa/totp` (sudo) devolve `secret`, `uri` (mostre como QR code) e `setup_token`.
2. `POST /auth/mfa/totp/confirm {"setup_token", "code"}` liga o TOTP e devolve 10 códigos de recuperação, exibidos
   uma vez. As outras sessões são encerradas e o usuário recebe um e-mail.
3. A partir daí `POST /auth/login` responde `401 MFA_REQUIRED` com `challenge` (válido por 5 min); o cliente envia
   `POST /auth/login/mfa {"challenge", "code"}`.

Um código vale uma vez, também entre réplicas; aceita ±30 s de diferença de relógio. Os códigos de recuperação
(`xxxxx-xxxxx`, sem diferenciar maiúsculas e espaços) são de uso único e avisam o usuário por e-mail. Desligar o TOTP
ou gerar novos códigos exige sudo e um código atual. O segredo é guardado cifrado (AES-256-GCM, preso à conta). O
`amr` da sessão é `["pwd","otp"]` (ou `"mfa"` com código de recuperação): papéis em `IDENTITY_MFA_REQUIRED_ROLES`
ou `authz.MFARoles` só valem aí, e `authz.RequireMFA()` verifica isso.

## Hooks e eventos

```go
identity.Hooks{
    OnRegister:      func(ctx, a) error { return profiles.Create(ctx, a.ID) }, // mesma transação
    OnDeleteAccount: func(ctx, a) error { return profiles.Delete(ctx, a.ID) },
    OnEvent:         func(ctx, e identity.Event) { metrics.Inc(string(e.Type)) }, // depois do commit
    TenantMember:    func(ctx, accountID, tenantID) (bool, error) { … },
}
```

Eventos: `registered`, `email_verified`, `login_succeeded`, `login_failed` (com `reason`), `logout`,
`logout_all`, `session_revoked`, `refresh_reused`, `password_reset`, `password_changed`, `sudo_confirmed`,
`email_change_requested`, `email_changed`, `profile_updated`, `account_deleted`, `account_disabled`,
`account_enabled`, `role_assigned`, `role_unassigned`, `tenant_switched`, `mfa_enabled`, `mfa_disabled`,
`recovery_code_used`, `recovery_codes_regenerated`, `identity_linked`, `identity_unlinked`, `passkey_added`,
`passkey_removed`, `org_created`, `org_updated`, `member_invited`, `invitation_accepted`, `member_removed`,
`api_key_created`, `api_key_revoked`. Os templates de e-mail (en, pt-BR) são trocados com
`identity.WithMailTemplate(locale, kind, subject, body)`.

## Produção

- **Store:** `identity/sqlstore` (Postgres, SQLite; BLinq). `sqlstore.WithPrefix("acme_")` renomeia as tabelas;
  o `Migrate` mantém a própria tabela de versões, separada das migrations do app.
- **Várias réplicas:** `identity/redislimiter` compartilha os limites via Redis/Valkey
  (`identity.WithLimiter(redislimiter.New(rdb))`); cai para memória enquanto o Redis estiver fora.
- **Segredo:** gere com `openssl rand -hex 32`, guarde num gerenciador de segredos e mantenha estável.
- **Origens:** um SPA em outro subdomínio precisa de `IDENTITY_TRUSTED_ORIGINS` e CORS com credenciais.
- **Administração de contas:** `MountAdmin`, ou `id.DisableAccount`, `id.AssignRole`, … no seu código. Atribuir um papel (`POST /admin/accounts/:id/roles`, `POST /orgs/:org/members/:account/roles`) e convidar exigem sudo.
- **Respostas longas:** `id.SessionCheck(c)` captura quem chama e devolve uma verificação que falha quando a sessão termina (logout, revogação, troca de senha, conta desativada) ou a API key é revogada; o stream do feed do notify a executa a cada heartbeat (`notify.StreamCheck(id.SessionCheck)`).

## Migrando de `AuthRoutes`

O `app.AuthRoutes` (cadastro, login, refresh e logout sobre um `UserLookup`/`UserCreator`) continua
funcionando; o `identity` o substitui quando o app precisa de verificação, recuperação, sessões, MFA ou papéis que
mudam sem novo login.

| Antes | Depois |
|---|---|
| `auth := nitro.NewAuth(cfg).WithStore(users, users)` | `id, _ := identity.New(cfg.Identity, identity.WithStore(sqlstore.New(db)))` + `sqlstore.Migrate` |
| `app.AuthRoutes("/auth", auth)` | `id.Mount(app, "/auth")` |
| `nitro.JWTMiddleware(auth.Provider())` | `id.Middleware()` — mesmos `c.Claims()`, `c.UserID()`, `c.TenantID()`, `nitro.RequireRole` |
| outros serviços validam o segredo compartilhado | `identity.NewVerifier` + `nitro.JWTMiddleware`, chaves de `/.well-known/jwks.json` |
| `POST /register` responde tokens | `202`, depois o link de verificação (`SkipEmailVerification` mantém o fluxo antigo) |
| `POST /login` responde tokens | `{"email", "password", "mode": "token"}` responde tokens; sem `mode`, o cookie de sessão |
| `POST /refresh`, `POST /logout` | mesmos caminhos; o refresh token gira e um reusado revoga a sessão |
| `User.Roles`, `User.TenantID` | `id.AssignRole(ctx, accountID, role, tenantID)`; troca de tenant com `POST /auth/tenant` |
| `User.Active = false` | `id.DisableAccount` |

Os usuários existentes são copiados uma vez pelo store: mantenha o hash bcrypt e o identity o verifica e refaz o
hash em argon2id no próximo login, então ninguém precisa redefinir a senha.

```go
for _, u := range oldUsers {
    now := time.Now()
    a := &identity.Account{ID: u.ID, Email: identity.NormalizeEmail(u.Email), Name: u.Name, PasswordHash: u.PasswordHash,
        Status: identity.StatusActive, EmailVerifiedAt: &now, CreatedAt: u.CreatedAt, UpdatedAt: now}
    if !u.Active { a.Status = identity.StatusDisabled }
    if err := store.CreateAccount(ctx, a); err != nil { … }
    for _, r := range u.Roles { _ = store.AssignRole(ctx, a.ID, r, u.TenantID) }
}
```

Os ids do `sqlstore` são UUIDs: mantenha o id antigo quando já for um (as chaves estrangeiras das suas tabelas
continuam valendo) ou mapeie ids inteiros para UUIDs novos. Marque endereços como verificados só quando o sistema
antigo os verificou. Tokens emitidos pelo `AuthRoutes` não são aceitos pelo `id.Middleware()`: os clientes entram
de novo uma vez após a troca (ou rode os dois middlewares lado a lado na transição).

## Testes

```go
k := identitytest.New(t, identity.Config{SkipEmailVerification: true}) // memória, relógio e mailer falsos
app := nitro.New(); k.ID.Mount(app, "/auth")
c := identitytest.NewClient(t, identitytest.Serve(t, app))
r := c.Do("POST", "/auth/login", map[string]any{"email": e, "password": pw, "mode": "token"})
k.Clock.Advance(16 * time.Minute)               // expira o access token
link := k.Mailer.Token(e, identity.MailVerifyEmail)
code := identitytest.TOTPCode(t, secret, k.Clock.Now())
```

`identitytest.StoreSuite(t, newStore)` verifica um `identity.Store` próprio contra o contrato.

## Checklist de segurança (OWASP ASVS 5.0)

Cada item aponta o teste que o cobre (em `identity/`, salvo indicação), agrupado pelos capítulos do ASVS: V6
(Autenticação), V7 (Gestão de sessão) e V8 (Autorização).

| ASVS | Requisito | Coberto por |
|------|-----------|-------------|
| V6 | Senhas de 12 a 128 caracteres, qualquer caractere; senhas comuns e de contexto recusadas | `TestPasswordPolicy`, `TestRegisterValidation` |
| V6 | Senhas guardadas com argon2id; bcrypt legado verificado e atualizado | `TestArgon2idHashVerify`, `TestLegacyBcryptVerifiesAndNeedsRehash`, `TestLegacyHashIsUpgradedOnLogin` |
| V6 | Sem enumeração de contas no cadastro, login, recuperação e reenvio | `TestHTTPNoEnumeration`, `TestRegisterExistingIsUniform`, `TestLoginFailuresAreUniformAndThrottled` |
| V6 | Força bruta limitada por conta e por IP, com `Retry-After`, sem bloqueio permanente | `TestLoginFailuresAreUniformAndThrottled`, `TestHTTPRateLimitRetryAfter`, `TestHTTPAccountThrottleRetryAfter`, `redislimiter: TestLoginLockout` |
| V6 | Tokens de recuperação aleatórios, de uso único, curtos, com hash em repouso; o reset encerra todas as sessões | `TestForgotAndResetPassword`, `TestHTTPRecoveryFlows`, `TestTokensAndSessionTokens` |
| V6 | Limite de e-mails por endereço para verificação e reset | `TestMailCapPerAddress` |
| V6 | Usuário avisado de troca de senha, de e-mail e de MFA | `TestChangePassword`, `TestSudoAndEmailChange`, `TestMFAFlow` |
| V6 | TOTP conforme a RFC 6238, uso único (também concorrente), ±1 passo, limitado | `otp: TestRFC6238Vectors`, `TestVerifyWindowAndReplay`; `TestMFAFlow`, `TestMFAConcurrentCode`, `TestMFABruteForceAndDrift` |
| V6 | Segredos de MFA cifrados e presos à conta; códigos de recuperação com hash e de uso único | `TestSealBindsAccountAndPurpose`, `TestMFAChallengeIntegrity`, `TestMFAFlow`, `sqlstore: TestMFAOnPostgres` |
| V6 | Passkeys resistentes a phishing: presas à origem e ao RP ID, verificação do usuário, cerimônias de uso único, detecção de clone | `passkey: TestSignInAttacks`, `TestRegistrationAttacks`, `TestCounterDetectsClones`; `TestPasskeyCeremonies`, `TestPasskeyRegistrationBinding` |
| V8 | Organizações: membros só veem as suas; sem escalada por convites, papéis ou API keys; o último dono fica | `TestOrgLifecycle`, `TestInvitationEdges`, `TestAPIKeys` |
| V8 | API keys: aleatórias, com hash, limitadas a permissões declaradas, revogáveis, com expiração, recusadas nas rotas da conta | `TestAPIKeys`, `TestOrgsHTTP` |
| V6 | Reautenticação antes de ações sensíveis | `TestHTTPSudoAndSessions`, `TestSudoAndEmailChange`, `TestPasswordConfirmThrottle` |
| V7 | Tokens de sessão aleatórios, com hash em repouso; cookie `HttpOnly`, `Secure`, `SameSite`, `__Host-` | `TestTokensAndSessionTokens`, `TestHTTPProductionCookieAttributes` |
| V7 | Timeouts de inatividade e absoluto; logout e logout em todos os dispositivos | `TestSessionTimeouts`, `TestLogoutAndLogoutAll` |
| V7 | Usuário lista e revoga suas sessões; a revogação alcança bearer tokens | `TestSessionsListAndRevoke`, `TestHTTPTokenFlow` |
| V7 | Rotação do refresh token com detecção de reuso, um vencedor sob concorrência | `TestRefreshRotationAndReuse`, `TestConcurrentRefreshHasOneWinner` |
| V7 | Sessões encerradas no reset de senha, na desativação da conta e em mudanças de MFA | `TestForgotAndResetPassword`, `TestDisableRevokesSessions`, `TestMFAFlow` |
| V7 | Requisições cross-site não fazem login nem escrevem com o cookie (também depois do MFA) | `TestHTTPCrossOriginProtection`, `TestMFACookieLoginIsSameOrigin` |
| V8 | Negar por padrão; permissões não declaradas falham no boot ou fecham | `authz: TestBootValidation`, `TestNotInstalledFailsClosed` |
| V8 | Políticas por registro (dono) em rotas e Resources | `authz: TestPolicies`, `TestResourceGuard`; `examples/modules/identity` |
| V8 | Isolamento de tenant; papéis por tenant; admins de tenant confinados | `TestTenantRolesAndSwitch`, `TestTenantIsolationOnResource`, `TestMountAdmin` |
| V8 | Mudanças de papel chegam aos tokens vivos; admins não escalam privilégio | `TestRoleChangesReachLiveTokens`, `authz: TestCoversPreventsEscalation` |
| V8 | Papéis sensíveis exigem MFA | `TestMFARoles`, `TestMFARequiredRoles`, `authz: TestBypassAndMFA` |
| V8 | Toda rota de um app com os quatro módulos × papel × tenant × anônimo × API key segue sua política; ids de outro tenant dão 404 | `examples/apps/saas: TestAuthorizationMatrix` |
| V8 | Atribuir papel e convidar exigem sudo | `TestRoleGrantsNeedSudo`; `examples/apps/saas: TestSudo` |
| V8 | O último dono fica, mesmo com remoções concorrentes | `sqlstore: TestRaceLastOwner` (memória, SQLite, Postgres) |
| V7 | Respostas longas (o stream do feed do notify) terminam com a sessão ou a API key | `TestSessionCheck`; `examples/apps/saas: TestDisabledAccountLosesFeedAndStream` |
| V6/V7 | Segredos de uso único vencem uma vez com 16 chamadas concorrentes no Postgres: refresh, TOTP, códigos de recuperação, links de login e de reset | `sqlstore: TestRaceRefreshRotation`, `TestRaceMFACodes`, `TestRaceEmailLinks` |
