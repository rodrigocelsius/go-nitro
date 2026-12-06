# Plano de ação — `identity`: autenticação e autorização completas para apps go-nitro

> Status: **aprovado em 2026-12-05 (D1–D7 conforme recomendação, com os extras)** — acompanhamento em [`README.md`](README.md) · Data: 2026-12-05 · Base: go-nitro `main` @ `bff4375` (v2.3.0 + 5 commits)
>
> Objetivo: oferecer um módulo **separado** e reutilizável que dê a qualquer sistema feito com go-nitro
> login, logout e todos os fluxos de conta (cadastro, verificação de e-mail, recuperação de senha, MFA,
> sessões por dispositivo) **e** autorização (papéis, permissões, políticas por recurso, multi-tenant),
> com uma instalação de um comando e zero configuração além de segredos e SMTP. A referência de
> implementação é o login do **pgharbor** (`modules/auth`), já endurecido por teste de invasão.

---

## Sumário

1. [Verificação de versão](#1-verificação-de-versão)
2. [O que o go-nitro já tem](#2-o-que-o-go-nitro-já-tem)
3. [Análise do login do pgharbor](#3-análise-do-login-do-pgharbor)
4. [Concorrentes em Go](#4-concorrentes-em-go)
5. [Posicionamento e princípios](#5-posicionamento-e-princípios)
6. [Arquitetura proposta](#6-arquitetura-proposta)
7. [Autenticação — especificação](#7-autenticação--especificação)
8. [Autorização — especificação](#8-autorização--especificação)
9. [Requisitos de segurança](#9-requisitos-de-segurança)
10. [DX: como um app usa](#10-dx-como-um-app-usa)
11. [Fases e entregas](#11-fases-e-entregas)
12. [Estratégia de testes](#12-estratégia-de-testes)
13. [Compatibilidade e migração](#13-compatibilidade-e-migração)
14. [Riscos](#14-riscos)
15. [Decisões em aberto](#15-decisões-em-aberto)

---

## 1. Verificação de versão

| Item | Situação |
|------|----------|
| Toolchain | O módulo novo seguirá o mínimo do repositório para adapters SQL (Go 1.25+); o pgharbor já usa Go 1.26. |
| go-nitro local (`main`) | Igual a `origin/main` após `git fetch` (0 commits à frente / 0 atrás). Árvore limpa. |
| Último release | **v2.3.0** (tags por módulo: `pkg/v2.3.0`, `domain/v2.3.0`, `adapters/auth/*/v2.3.0`, …) |
| Não lançado em `main` | 5 commits após v2.3.0: `Store.DeleteWhere`, `App/Group.Handle`, `Store.Insert` sem RETURNING, `money` (aritmética exata), correções em validator e codegen. |
| pgharbor | Usa go-nitro **v2.2.0** em todos os módulos (`go.work` com 15 módulos) → **um release atrás**. |
| Pendência externa | Branch do dependabot `adapters/auth/oauth2/minor-and-patch-…` aberto no remoto. |

**Ação recomendada (fora do escopo deste módulo, decidir à parte):** atualizar o pgharbor para v2.3.0
(`go get github.com/rodrigocelsius/go-nitro/...@v2.3.0` por módulo + `go work sync` + testes) e avaliar o PR do dependabot.

---

## 2. O que o go-nitro já tem

| Peça | Onde | Observação |
|------|------|------------|
| `nitro.NewAuth(cfg).WithMemoryStore()` + `app.AuthRoutes("/auth", auth)` | `pkg/auth_builder.go`, `usecases/auth.go` | `register`, `login`, `refresh`, `logout`. Rate limit por IP e por conta, dummy hash contra timing. |
| JWT HS256 / RS/ES/EdDSA, rotação de chaves, JWKS, revogação (memória ou Redis) | `adapters/auth/jwt`, `jwt/redisrevocation` | Base sólida para tokens de acesso. |
| bcrypt | `adapters/auth/bcrypt` | Sem argon2id; sem rehash automático. |
| Sessões server-side (memória, Redis, Valkey) + `LoginSession`/`LogoutSession` | `adapters/auth/session`, `pkg/session_login.go` | Anti-fixation correto; sem listagem por dispositivo. |
| OAuth2 (Google, GitHub, custom), OIDC/JWKS, Keycloak | `adapters/auth/oauth2`, `oidc`, `keycloak` | Login social já existe. |
| Web/Mobile BFF, CSRF | `pkg/bff.go` | Cookie HttpOnly + CSRF para SPA. |
| Autorização | `RequireRole`, `RequireRoles` + `WithBypassRoles`, `SetDefaultResourceMiddleware`, `TenantMiddleware` | **Só RBAC plano por papel no token.** Sem permissões, sem políticas por registro, sem papéis por tenant. |
| CLI | `nitrogen install auth-jwt` / `auth-keycloak` | Gera env + stub; não há fluxo de conta completo. |

**Lacunas do core para "login completo":** verificação de e-mail, esqueci/redefinir senha, troca de senha
com revogação de sessões, troca de e-mail, MFA (TOTP + códigos de recuperação), passkeys, listagem/revogação
de sessões por dispositivo, reautenticação para ações sensíveis, e-mails transacionais, persistência SQL
(hoje `UserLookup`/`UserCreator` ficam a cargo do app), auditoria, permissões e políticas.
Além disso, `Register` responde **409 `EMAIL_EXISTS`**, o que permite enumerar contas.

---

## 3. Análise do login do pgharbor

Módulo `modules/auth` (~18 mil linhas Go, Clean Architecture, go-nitro + BLinq/pgx, outbox NATS).

### 3.1 Fluxos existentes

| Fluxo | Rotas | Implementação |
|-------|-------|---------------|
| Cadastro | `POST /v1/auth/signup` | Sempre 202; e-mail já existente não é revelado (reenvia verificação se não verificado). |
| Verificação | `POST /v1/auth/verify`, `/resend` | Token 256 bits, guardado como SHA-256, uso único, TTL 48 h. |
| Login | `POST /v1/auth/signin` | Normaliza e-mail; dummy hash para e-mail inexistente; throttle por e-mail (10 falhas / 15 min); recusa não verificado **após** a senha conferir; SSO obrigatório por organização; MFA → devolve `challenge`. |
| MFA | `POST /v1/auth/mfa`, `/v1/me/mfa/*` | TOTP RFC 6238 (±1 passo), **anti-replay** (`mfa_last_step`), segredo cifrado AES-256-GCM, 10 códigos de recuperação com hash, throttle próprio. |
| Passkeys | `/v1/auth/passkey/*`, `/v1/me/passkeys` | go-webauthn; cerimônias de uso único em tabela. |
| Recuperação | `/v1/auth/recover`, `/reset` | TTL 1 h; ao redefinir: revoga sessões e marca e-mail como verificado. |
| Perfil | `GET/PATCH /v1/me` | Troca de senha exige a atual, revoga sessões e emite uma nova. |
| Logout global | `POST /v1/me/sessions/revoke` | Coluna `sessions_since`: tokens com `iat` anterior são recusados. |
| LGPD | `/v1/me/export`, `/v1/me/delete` | Exportação e exclusão com confirmação por e-mail + senha. |
| Extras | OAuth server, device grant, SCIM 2.0, SAML SSO, organizações, convites, API keys, operadores, auditoria | Específicos de plataforma B2B; fora do escopo do núcleo. |

### 3.2 Modelo de sessão

- Token de sessão = **JWT HS256 de 12 h**, sem refresh. Papéis no token: `account`, `mfa`, `operator`, `operator:<role>`.
- Segredo derivado de `HMAC(master, issuer + ":session")` e **compartilhado por todos os serviços**.
- O frontend (Next.js) guarda o token em cookie HttpOnly; `logout` do console **só apaga o cookie**.
- Os demais serviços validam a vivacidade consultando `GET /v1/me` com cache de 15 s (`platform/orgauth`).

### 3.3 Pontos fortes a reaproveitar (portar, não copiar às cegas)

1. Respostas uniformes contra enumeração (signup, resend, recover) e dummy hash.
2. Tokens de uso único: 256 bits, armazenados como hash, por finalidade, TTL por finalidade, "consumir" atômico (`UseToken` devolve `ok`).
3. TOTP com anti-replay e segredo cifrado (`secretbox`), códigos de recuperação com hash e normalização.
4. Throttle por conta independente do IP; throttle separado para o segundo fator.
5. Revogação em massa por carimbo de tempo (`sessions_since`) — simples e barato.
6. Revogar sessões em reset/troca de senha, mudança de papel e desativação de MFA.
7. Eventos (outbox) e auditoria de login; e-mails com i18n (en / pt-BR).
8. Clean Architecture com `Store`, `Hasher`, `Sealer`, `Tokens`, `Mailer` como portas → fácil de testar com memstore.

### 3.4 Lacunas e riscos encontrados

| # | Lacuna | Impacto | Como o novo módulo resolve |
|---|--------|---------|----------------------------|
| G1 | **Logout não invalida o token no servidor**: o console apaga o cookie, mas o JWT continua válido por até 12 h. Só existe "sair de todos os dispositivos". | Token copiado/roubado sobrevive ao logout. | Sessão com ID (`sid`) em tabela; logout revoga a linha; validação consulta a sessão (com cache curto). |
| G2 | Sem refresh token; sessão fixa de 12 h, sem expiração por inatividade. | UX (relogin a cada 12 h) e janela de exposição longa. | Access 15 min + refresh rotativo com detecção de reuso; timeout ocioso + absoluto. |
| G3 | Sem lista de sessões/dispositivos nem revogação individual. | Usuário não vê nem encerra um dispositivo específico. | `GET /sessions`, `DELETE /sessions/:id` com user-agent, IP aproximado, último uso. |
| G4 | Throttle em memória, por réplica. | Com N réplicas, N× tentativas. | Interface `Limiter` com backend Redis/Valkey e fallback em memória. |
| G5 | Segredo HS256 derivado e compartilhado entre serviços. | Qualquer serviço que conheça o master pode **emitir** sessões. | Padrão assimétrico (EdDSA) + JWKS: só o emissor assina; os demais só verificam. |
| G6 | Cookie `secure` depende de `BERTH_SECURE_COOKIES=true` (padrão falso). | Esquecer a variável em produção expõe o cookie em HTTP. | Seguro por padrão; relaxado apenas com `NITRO_ENV=development`. Prefixo `__Host-`. |
| G7 | Sem troca de e-mail e sem reautenticação ("modo sudo") genérica. | Ações sensíveis dependem de senha inline caso a caso. | Fluxo de troca de e-mail com confirmação + aviso ao e-mail antigo; `POST /confirm-password` com janela de 10 min. |
| G8 | Sem e-mails de alerta de segurança (senha trocada, MFA desligado, novo dispositivo). | Usuário não percebe tomada de conta. | Notificações opcionais por evento. |
| G9 | Política de senha com regra de composição (letra + dígito, mín. 10). | Diverge do NIST SP 800-63B-4 (comprimento + lista de senhas vazadas, sem composição). | `PasswordPolicy` configurável: mín. 12, máx. 128, sem composição, verificação HIBP (k-anonymity) opcional. |
| G10 | Hash de senha: bcrypt (via `nitro.PasswordHasherAdapter`). | Limite de 72 bytes; argon2id é a 1ª escolha do OWASP. | argon2id padrão + verificação de bcrypt legado com **rehash no login**. |
| G11 | Autorização espalhada: papéis como strings no token + checagens à mão nos handlers. | Difícil reaproveitar em outros sistemas. | Pacote `authz` com permissões, papéis, papéis por tenant e políticas (seção 8). |

---

## 4. Concorrentes em Go

### 4.1 Frameworks web Go — o que entregam de auth "de fábrica"

| Framework | Autenticação nativa | Autorização nativa | Fluxos de conta (cadastro, reset, verificação, MFA) |
|-----------|--------------------|--------------------|-------------------------------------------------------|
| **Gin** | Basic Auth; JWT e sessões via `gin-contrib` / terceiros | Nenhuma | Não |
| **Echo** | Middlewares BasicAuth, KeyAuth, JWT (`echo-jwt`), CSRF, sessão (`echo-contrib`) | Casbin via contrib | Não |
| **Fiber v3** | BasicAuth, KeyAuth, sessão (reescrita na v3), CSRF com sessão e CSRF sem token (`Sec-Fetch-Site`/`Origin`), limiter | Nenhuma | Não |
| **Chi** | `jwtauth` (lestrrat jwx) | Nenhuma | Não |
| **Beego** | Módulo de sessão; filtro de auth | Nenhuma nativa | Não |
| **GoFrame** | `gsession`, utilitários JWT de terceiros | Nenhuma | Não |
| **go-kratos** (microsserviços) | Middleware `auth/jwt` + `selector` por rota | Nenhuma | Não |
| **go-zero** | JWT declarado na config da rota | Nenhuma | Não |
| **Encore** | `//encore:authhandler` tipado; dados de auth propagados entre serviços | Checagem manual no endpoint | Não (recomenda IdP externo) |
| **Buffalo** | Gerador `buffalo-auth` (login/logout/cadastro) | Nenhuma | Parcial — **projeto arquivado** |
| **PocketBase** (backend-as-a-library) | Senha, OTP por e-mail, OAuth2, **MFA**, verificação, reset, troca de e-mail, impersonação; token stateless invalidado por `tokenKey` por usuário | **Regras de API declarativas** por coleção (expressões sobre `@request.auth`) | **Sim, completo** |
| **go-nitro hoje** | JWT, sessões, OAuth2/OIDC/Keycloak, BFF, CSRF, throttle | `RequireRole(s)`, default resource middleware, tenant | Parcial (register/login/refresh/logout) |

**Leitura:** nenhum framework web Go generalista entrega **fluxos de conta completos + autorização** integrados.
Só middlewares. O único "batteries included" em Go é o **PocketBase**, que é uma plataforma (banco embutido,
admin UI) e não um framework para o seu próprio domínio. **Esta é a lacuna que o go-nitro pode ocupar:**
"Laravel Fortify + Gates/Policies para Go", headless, com convenção sobre configuração e instalação pela CLI.

### 4.2 Bibliotecas de autenticação em Go

| Projeto | Tipo | Cobre | Limitações para nosso caso |
|---------|------|-------|----------------------------|
| **Authboss** (`aarondl/authboss/v3`) | Biblioteca modular | register, auth, confirm, recover, lock, remember, logout, expire, OAuth2, 2FA (TOTP, SMS, recovery) | Orientada a HTML/form; config extensa; storage por interfaces "na mão"; sem API JSON/refresh/dispositivos prontos. **Melhor referência de modularização.** |
| **Goth** | Biblioteca | Login social (dezenas de provedores) | Só OAuth. |
| **scs**, **gorilla/sessions** | Biblioteca | Gerenciamento de sessão | Só sessão. |
| **go-webauthn**, **pquerna/otp** | Biblioteca | Passkeys, TOTP | Primitivas. |
| **zitadel/oidc**, **coreos/go-oidc** | Biblioteca | Cliente/servidor OIDC | Primitivas. |

### 4.3 Servidores de identidade escritos em Go (concorrem como "não implemente, use isto")

| Projeto | Destaques | Custo de adoção |
|---------|-----------|-----------------|
| **Ory Kratos** | API-first, fluxos self-service (login, registro, recuperação, verificação, settings), sessões, passkeys, code; navegador vs. nativo com CSRF. SSO/SCIM/SAML na licença paga. | Serviço extra, schema próprio de identidade, UI sua. |
| **Zitadel** | IdP completo multi-tenant, OIDC/SAML, actions. | Pesado para apps pequenos. |
| **Casdoor** | IdP com UI, OAuth/OIDC/SAML/CAS, RBAC via Casbin. | Serviço extra. |
| **Hanko** | Foco em passkeys/passwordless, web components. | Serviço extra. |
| **Authelia** | SSO/2FA para proxy reverso. | Outro problema (proteger apps de terceiros). |
| **SuperTokens** (SDK Go; core em Java) | Sessões com refresh rotativo e **detecção de roubo por reuso** — referência para nosso refresh. | Core em Java. |

### 4.4 Autorização em Go

| Projeto | Modelo | Forma | Observação |
|---------|--------|-------|------------|
| **Casbin** | ACL / RBAC / ABAC (arquivo de modelo + políticas) | Biblioteca embutida | A mais adotada em Go; DSL própria; adapters para vários bancos. |
| **OPA** (Rego) | Policy-as-code genérico | Lib ou sidecar | Poderoso, curva de aprendizado alta. |
| **Cerbos** | RBAC/ABAC policy-as-code (YAML) | Serviço (PDP) | Bom para times de segurança separados. |
| **OpenFGA**, **SpiceDB**, **Ory Keto**, **Permify** | ReBAC (Zanzibar) | Serviço | Excelente para compartilhamento fino (docs, pastas); hop de rede. |
| **Oso** | Polar | Lib → foco migrou para Oso Cloud | Evitar como dependência nova. |

**Conclusão para o design:** o núcleo deve resolver os **80 % comuns em código Go tipado e sem serviço extra**
(RBAC com permissões + papéis por tenant + políticas por registro, estilo Laravel Gate/Policy e regras do
PocketBase), e expor uma **interface `Authorizer`** para plugar Casbin, OpenFGA/SpiceDB ou Cerbos quando o
app precisar de ReBAC/ABAC corporativo.

### 4.5 Referências fora de Go usadas como régua de DX

- **Laravel Fortify / Sanctum / Jetstream** — backend headless de auth (login, registro, reset, verificação, troca de senha/perfil, 2FA, confirmação de senha), cookie para SPA e tokens para API, "sair de outras sessões". **Gates & Policies** para autorização.
- **Rails 8** `generate authentication` — modelo `Session` em banco, reset de senha, `rate_limit`; sem cadastro/2FA (starter kit).
- **Django allauth**, **AdonisJS auth** — guards múltiplos (sessão, token) sobre o mesmo usuário.

---

## 5. Posicionamento e princípios

1. **Um comando, tudo funcionando:** `nitrogen install identity` gera env, migrations e o wiring; o app sobe com
   todos os endpoints e com `SetDefaultResourceMiddleware` já apontando para a identidade.
2. **Headless e API-first:** JSON (RFC 9457 para erros, códigos estáveis). A UI é do app (SPA, Next, mobile). Templates de e-mail substituíveis.
3. **Seguro por padrão, configurável por exceção:** os padrões seguem OWASP ASVS 5.0 (cap. V6 Autenticação, V7 Sessão, V8 Autorização) e NIST SP 800-63B-4.
4. **Separado do core:** novo módulo `identity/` com `go.mod` próprio; **nenhuma refatoração** em `pkg/`, `domain/`, `usecases/`. Se uma integração exigir mudança no core (ver 8.6), ela será mínima e isolada em commit próprio.
5. **Dois "guards" sobre a mesma sessão:** cookie (navegador) e bearer (API/mobile) compartilham a tabela de sessões → a lista de dispositivos é única.
6. **Portas e adaptadores:** `Store`, `Mailer`, `Limiter`, `Hasher`, `Sealer`, `Authorizer`, `Events` — memória para dev/testes; SQL (BLinq) e Redis/Valkey para produção.
7. **Convenções do go-nitro:** BLinq + goose, UUID v7, `nitro.Parse`, `c.OK`, `ConfigOf`, telemetria OTEL, transações ambientes, efeitos colaterais em `AfterCommit`.

---

## 6. Arquitetura proposta

### 6.1 Layout

```text
identity/                          # módulo github.com/rodrigocelsius/go-nitro/identity/v2
  go.mod                           # deps: pkg, domain, x/crypto (argon2), adapters/auth/jwt
  identity.go                      # New(cfg, opts...) *Identity · (*Identity).Mount(app, prefix) · Middleware()
  config.go                        # Config (ConfigOf), padrões, validação
  account/                         # domínio puro: Account, e-mail, política de senha, erros
  token/                           # tokens de uso único (finalidade, TTL, hash)
  mfa/                             # TOTP (anti-replay), códigos de recuperação
  session/                         # Session, rotação de refresh, família, timeouts
  service/                         # casos de uso (signup, login, logout, reset, mfa, sessions, email change, sudo, delete)
  ports.go                         # Store, Mailer, Limiter, Hasher, Sealer, Events, Clock, IDGen
  httpapi/                         # handlers + rotas + DTOs (nitro.Parse / c.OK) + guards cookie/bearer
  authz/                           # permissões, papéis, papéis por tenant, políticas, middlewares
  mail/                            # LogMailer (dev) + SMTP; templates en / pt-BR
  hash/                            # argon2id + verificação de bcrypt legado + NeedsRehash
  limiter/                         # memória (padrão) ; redis/valkey em submódulo
  memstore/                        # Store em memória (dev, testes)
  identitytest/                    # helpers: relógio falso, mailer de captura, app de teste
  store/sql/                       # submódulo: Store BLinq + migrations goose embutidas
  limiter/redis/                   # submódulo: Limiter Redis/Valkey
  passkey/                         # submódulo (fase 3): WebAuthn via go-webauthn
  authz/casbin/                    # submódulo opcional (fase 4): Authorizer sobre Casbin
examples/v1/identity/              # app de referência gerado pela CLI
docs/guide/identity.md · docs/guide/authorization.md (+ docs/pt)
cmd/nitrogen/install_identity.go   # `nitrogen install identity`
```

Submódulos com dependências pesadas (pgx, go-redis, go-webauthn, casbin) ficam fora do `go.mod` do núcleo,
seguindo o padrão já usado em `adapters/` e `data/adapter/`.

### 6.2 Esquema de dados (prefixo configurável, padrão `auth_`)

| Tabela | Colunas principais |
|--------|--------------------|
| `auth_accounts` | `id` (UUID v7), `email` (único, `lower()`), `name`, `password_hash`, `email_verified_at`, `status` (`active`/`disabled`), `mfa_secret` (cifrado), `mfa_enabled_at`, `mfa_last_step`, `sessions_since`, `authz_version`, `last_sign_in_at`, `tenant_id` (opcional), timestamps |
| `auth_tokens` | `id`, `account_id`, `purpose` (`verify_email`, `reset_password`, `mfa_challenge`, `change_email`, `magic_link`), `token_hash` (único), `payload` (ex.: novo e-mail), `expires_at`, `used_at` |
| `auth_sessions` | `id` (= `sid`), `account_id`, `refresh_hash`, `family_id`, `prev_refresh_hash`, `amr` (`pwd`, `otp`, `passkey`, `oauth`), `mfa_at`, `sudo_until`, `user_agent`, `ip`, `remember`, `idle_expires_at`, `absolute_expires_at`, `last_used_at`, `revoked_at`, `revoke_reason` |
| `auth_recovery_codes` | `id`, `account_id`, `code_hash`, `used_at` |
| `auth_identities` | `id`, `account_id`, `provider`, `subject`, `email`, timestamps (OAuth/OIDC vinculados) |
| `auth_passkeys` | como no pgharbor (fase 3) |
| `auth_roles` | `id`, `name`, `tenant_id` nulo = global, `permissions` (`text[]`) — opcional quando os papéis são declarados em código |
| `auth_role_assignments` | `account_id`, `role`, `tenant_id` (nulo = global) |
| `auth_audit` | `id`, `account_id`, `event`, `ip`, `user_agent`, `metadata` JSONB, `created_at` (opcional; padrão é emitir eventos) |

O app guarda seus dados de perfil em tabela própria referenciando `auth_accounts.id`
(hook `OnSignUp` na mesma transação — ver 10.3).

### 6.3 Modelo de sessão (resolve G1, G2, G3, G5)

```text
login ──► cria auth_sessions(sid) ──► entrega:
            • navegador: cookie __Host-nitro_session = token opaco (256 bits, guardado como hash)
            • API/mobile: access JWT (15 min, claims sub, sid, amr, tid, roles, azv) + refresh opaco rotativo

request (cookie)  ──► hash(token) → sessão viva? idle/absoluto ok? → desliza idle → Claims no ctx
request (bearer)  ──► verifica JWT (EdDSA/JWKS) → [opcional] sid ainda vivo? (cache 15 s) → Claims no ctx
refresh           ──► refresh atual? → rotaciona (novo hash, mesmo family_id)
                      refresh ANTERIOR reapresentado? → reuso = roubo → revoga a família inteira + evento
logout            ──► revoked_at = now (sessão atual) + apaga cookie / revoga JWT jti
logout-all        ──► sessions_since = now + revoga todas as linhas
```

- Timeouts padrão: ocioso 7 dias / absoluto 30 dias; "lembrar-me" 30 / 90 dias; access JWT 15 min.
- Novo `sid` em todo login, conclusão de MFA e troca de senha (anti-fixation).
- Checagem de `sid` no bearer é **ligada por padrão** com cache em memória de 15 s (padrão já usado no pgharbor
  via `/v1/me`); desligável para serviços que aceitam a janela de 15 min.
- Chave de assinatura: EdDSA gerada/rotacionada (`NewWithKeys`, `RotateSigningKey`) com `GET /.well-known/jwks.json`;
  HS256 aceito quando só existe um serviço.

---

## 7. Autenticação — especificação

### 7.1 Endpoints (prefixo padrão `/auth`)

| Método e rota | Auth | Descrição |
|---------------|------|-----------|
| `POST /register` | público | Cria conta não verificada; **sempre 202** (e-mail existente recebe aviso "você já tem conta" em vez de erro). Opção `RequireVerifiedEmail=false` para apps internos. |
| `POST /verify-email` · `POST /verify-email/resend` | público | Token de 48 h; resend sempre 202. |
| `POST /login` | público | `{email, password, remember}` → sessão **ou** `{mfa_required, challenge, methods}`. |
| `POST /login/mfa` | público (challenge) | TOTP ou código de recuperação. |
| `POST /login/magic-link` · `POST /login/magic-link/verify` | público | Fase 3 — link/código por e-mail (passwordless). |
| `GET /oauth/:provider` · `GET /oauth/:provider/callback` | público | Fase 3 — reaproveita `adapters/auth/oauth2`/`oidc`; vincula em `auth_identities`; recusa e-mail não verificado pelo provedor. |
| `POST /refresh` | refresh | Rotação com detecção de reuso. |
| `POST /logout` | sessão | Revoga a sessão atual. |
| `POST /logout-all` | sessão | Revoga todas (opção `keep_current`). |
| `GET /me` · `PATCH /me` | sessão | Conta + papéis/permissões efetivos no tenant atual. |
| `POST /password/forgot` · `POST /password/reset` | público | TTL 1 h; reset revoga sessões e verifica o e-mail. |
| `POST /password/change` | sessão + senha atual | Revoga as outras sessões, renova a atual, envia alerta. |
| `POST /email/change` · `POST /email/confirm` | sessão + sudo | Confirmação no e-mail novo; alerta no antigo. |
| `POST /confirm-password` | sessão | Abre janela "sudo" de 10 min na sessão (`sudo_until`). |
| `GET /sessions` · `DELETE /sessions/:id` | sessão | Dispositivos ativos; revogação individual. |
| `GET /mfa` · `POST /mfa/totp` · `POST /mfa/totp/confirm` · `DELETE /mfa/totp` · `POST /mfa/recovery-codes` | sessão + sudo | Ativa/desativa TOTP; regenera códigos (mostrados uma vez). |
| `GET /passkeys` · `POST /passkeys/begin` · `POST /passkeys` · `DELETE /passkeys/:id` · `POST /login/passkey/*` | — | Fase 3. |
| `DELETE /me` | sessão + sudo | Exclusão da conta (LGPD art. 18, VI); hook para o app apagar/anonimizar dados. |
| `GET /csrf` | público | Apenas no modo cookie, se o app não usar proteção `Sec-Fetch-Site`. |

### 7.2 Erros (RFC 9457, `code` estável)

`INVALID_CREDENTIALS` 401 · `EMAIL_NOT_VERIFIED` 403 · `MFA_REQUIRED` 401 · `MFA_INVALID_CODE` 401 ·
`TOO_MANY_ATTEMPTS` 429 (+ `Retry-After`) · `TOKEN_INVALID` 400 · `WEAK_PASSWORD` 422 · `REAUTH_REQUIRED` 403 ·
`SESSION_REVOKED` 401 · `ACCOUNT_DISABLED` 401 (mesma mensagem que credencial inválida para anônimos) · `FORBIDDEN` 403.

### 7.3 Ganchos (hooks) e eventos

`OnSignUp(ctx, acc)` (na transação) · `OnLogin` · `OnLogout` · `OnPasswordChanged` · `OnEmailChanged` ·
`OnMFAChanged` · `OnAccountDeleted` · `OnSuspiciousRefresh`. Eventos tipados publicados via `nitro.AfterCommit`
(fila do app, se houver) e opcionalmente gravados em `auth_audit`. Claims customizadas: `ClaimsFunc(ctx, acc) map[string]any`.

---

## 8. Autorização — especificação

Objetivo: o app declara **o que existe** (permissões e papéis) e **regras por registro** (políticas); o módulo
resolve, faz cache e aplica nos Resources e rotas sem código repetido.

### 8.1 Permissões e papéis (RBAC)

```go
var Perms = authz.Define(
    authz.Resource("products", "read", "create", "update", "delete", "publish"),
    authz.Resource("orders", "read", "create", "refund"),
)

var Roles = authz.Roles{
    "admin":   {"*"},                                   // curinga total
    "manager": {"products.*", "orders.read", "orders.refund"},
    "seller":  {"products.read", "orders.read", "orders.create"},
}
```

- Permissão = `recurso.ação`; curingas `recurso.*` e `*`. Validação em tempo de boot: papel com permissão inexistente → erro em `app.Err()`.
- Papéis em código (padrão, versionados no git) **ou** em banco (`auth_roles`) para apps com papéis editáveis pelo cliente — mesmo `Authorizer`.
- Papéis atribuídos à conta (`auth_role_assignments`), **globais ou por tenant**. O token carrega os papéis do tenant ativo e `azv` (versão); permissões são resolvidas no servidor (cache em memória invalidado por `authz_version`) — sem tokens inchados.
- Super-admin via `authz.BypassRoles("super_admin")`, coerente com `WithBypassRoles` existente.

### 8.2 Uso em rotas e Resources

```go
api.Post("/reports/export", h.Export, authz.Can("reports.export"))
api.Get("/billing", h.Billing, authz.CanAny("billing.read", "admin.*"))

app.Resource(&Product{}, repo, nitro.ResourceConfig{
    Middleware: []nitro.Handler{authz.ResourceGuard("products")}, // GET→read, POST→create, PUT/PATCH→update, DELETE→delete
    Commands:   ...,                                               // Commands: permission "products.<nome>" automaticamente
})
```

`authz.ResourceGuard` usa os slots `Middleware/ReadMiddleware/WriteMiddleware` que o `ResourceConfig` já tem →
**nenhuma mudança em `pkg/`**.

### 8.3 Políticas por registro (estilo Laravel Policy / regras do PocketBase)

```go
authz.Policy(func(ctx context.Context, u authz.Subject, p *Product) bool {
    return u.Can("products.update") && (p.OwnerID == u.ID || u.HasRole("manager"))
}).For("products.update", "products.delete")

// no handler / hook:
if err := authz.Authorize(c, "products.update", product); err != nil { return err } // 403
```

- Em Resources: `BeforeWrite`/`BeforeDelete` chamam `authz.Authorize` com o registro carregado (o request já é acessível por `nitro.RequestFrom(ctx)`).
- `authz.Subject` = conta + tenant + papéis + permissões efetivas; obtido com `authz.From(c)`.

### 8.4 Multi-tenant / organizações

- Integra com `nitro.TenantMiddleware`: o claim `tid` vem da sessão; `POST /auth/tenant/switch` troca o tenant ativo (valida associação) e reemite o token.
- Papéis por tenant: o mesmo usuário é `admin` na empresa A e `seller` na B.
- Fase 4 (opcional): pacote `identity/orgs` com organizações, membros, convites e API keys com escopo — portado do pgharbor (`domain/org`, `domain/apikey`), sem SCIM/SAML.

### 8.5 Motores externos

Interface única:

```go
type Authorizer interface {
    Can(ctx context.Context, s Subject, perm string, resource any) (bool, error)
}
```

Implementações: padrão (RBAC + políticas), `authz/casbin` (fase 4) e documentação para OpenFGA/SpiceDB/Cerbos.

### 8.6 Ponto que pode exigir mudança mínima no core

Escopo de **listagem** por dono (ex.: vendedor só lista os próprios pedidos) é análogo ao `TenantScope`.
Hoje o `ResourceConfig` só tem `TenantScope`/`TenantColumn` (uma coluna, List/Get/Create/Update/Delete) e **não
tem hook de listagem**. Contorno sem mudar o core: em models sem tenant, `TenantColumn: "owner_id"` +
`TenantScope` devolvendo o ID do `Subject` (com bypass para papéis gerenciais) — funciona, mas ocupa o slot de
tenant. Solução definitiva: propor um campo `ResourceConfig.Scope func(c *domain.Ctx) (column string, value any, ok bool)`
(somado ao tenant) em PR separado, com teste de contrato.

---

## 9. Requisitos de segurança

| Área | Requisito (padrão) |
|------|--------------------|
| Senhas | argon2id (m=19 MiB, t=2, p=1 — OWASP); verificação de bcrypt legado e rehash no login; mín. 12, máx. 128 caracteres; Unicode NFKC; sem regra de composição; checagem opcional em lista de vazadas (HIBP k-anonymity) e lista local de senhas comuns. |
| Enumeração | Respostas idênticas em register/forgot/resend/magic-link; dummy hash; tempo equalizado; mensagem única para conta inexistente, senha errada e conta desativada. |
| Força bruta | Limite por IP (rotas públicas), por conta (falhas de senha e de MFA, separadas) e global; janelas com backoff; **sem bloqueio permanente** (evita DoS contra a vítima); backend compartilhado (Redis/Valkey). |
| Tokens de uso único | 256 bits `crypto/rand`; armazenados como SHA-256; por finalidade; TTL curto; consumo atômico; emitir um novo invalida os anteriores da mesma finalidade. |
| Sessões | ID novo em login/MFA/troca de senha; timeouts ocioso + absoluto; revogação individual e global; refresh rotativo com detecção de reuso; logout revoga no servidor. |
| Cookies | `__Host-` prefixo, `Secure` (relaxado só em `development`), `HttpOnly`, `SameSite=Lax`, `Path=/`. |
| CSRF | Modo cookie: verificação `Sec-Fetch-Site`/`Origin` (padrão `net/http.CrossOriginProtection` do Go 1.25+) + token double-submit opcional (reusa `StandaloneCSRF`). |
| JWT | EdDSA por padrão com `kid` e JWKS; `aud`/`iss` validados; claims `sid`, `amr`, `azv`; rotação de chave sem downtime. |
| MFA | TOTP ±1 passo com anti-replay; segredo AES-256-GCM (chave derivada via HKDF do segredo mestre); 10 códigos de recuperação com hash; desativar exige sudo + código; operadores/papéis marcados podem **exigir** MFA. |
| Reautenticação | Ações sensíveis (trocar e-mail, MFA, excluir conta, gerar API key) exigem `sudo_until` válido. |
| Redirecionamentos | Allowlist de `redirect_to`/origens; nunca redirecionar para URL arbitrária. |
| Notificações | E-mail em: senha alterada, e-mail alterado (para o antigo), MFA ligado/desligado, novo dispositivo (opcional), refresh reutilizado. |
| Logs e telemetria | Nunca registrar senhas, tokens, segredos TOTP ou códigos; spans OTEL sem PII sensível; eventos de auditoria estruturados. |
| LGPD | Exportação e exclusão de conta; retenção configurável de `auth_audit` e sessões revogadas. |
| Conformidade | Checklist ASVS 5.0 V6/V7/V8 anexado ao guia, com o teste que cobre cada item. |

---

## 10. DX: como um app usa

### 10.1 Instalação

```bash
nitrogen new shop --module github.com/acme/shop
nitrogen install postgresql
nitrogen install identity            # env (IDENTITY_*, SMTP_*), migrations goose, wiring em main/routes, exemplo de papéis
nitrogen install redis               # opcional: limiter e cache de sessões compartilhados
```

### 10.2 Wiring gerado (mínimo)

```go
id, err := identity.New(cfg.Identity,
    identity.WithSQLStore(db),           // BLinq + migrations
    identity.WithRoles(authz.Roles{...}),
)
id.Mount(app, "/auth")                                  // todos os endpoints da seção 7
app.SetDefaultResourceMiddleware(id.Middleware())       // cookie ou bearer, automaticamente
app.Use(nitro.TenantMiddleware(...))                    // se multi-tenant
```

### 10.3 Ligando o perfil do app à conta

```go
identity.OnSignUp(func(ctx context.Context, acc identity.Account) error {
    return customers.Create(ctx, &Customer{AccountID: acc.ID, Name: acc.Name}) // mesma transação
})
```

### 10.4 Configuração (`nitro.ConfigOf`)

`IDENTITY_SECRET` (obrigatório, ≥ 32 bytes) · `IDENTITY_ISSUER` · `IDENTITY_APP_URL` (links de e-mail) ·
`IDENTITY_REQUIRE_VERIFIED_EMAIL` (true) · `IDENTITY_ACCESS_TTL` (15m) · `IDENTITY_SESSION_IDLE` (168h) ·
`IDENTITY_SESSION_ABSOLUTE` (720h) · `IDENTITY_MFA_REQUIRED_ROLES` · `SMTP_URL` · `IDENTITY_HIBP` (false).
Sem SMTP em `development` → `LogMailer` (links no log).

### 10.5 Cliente

- OpenAPI gerado (`nitrogen openapi` passa a reconhecer `id.Mount`).
- Exemplo em `examples/v1/identity` + snippets de SPA (cookie) e mobile (bearer + refresh).

---

## 11. Fases e entregas

Cada fase termina com `go test ./...` (incluindo `-race`), `nitrogen doctor`, docs e entrada no `CHANGELOG.md`.
Estimativas em dias de trabalho focado.

| Fase | Escopo | Entregáveis | Estimativa |
|------|--------|-------------|------------|
| **F0 — Preparação** | Aprovar decisões (seção 15); criar módulo `identity/` vazio no `go.work`/replaces; ADR curta. | `identity/go.mod`, ADR, este plano aprovado. | 0,5 |
| **F1 — Núcleo de autenticação** | Domínio (account, token, policy), hash argon2id + legado, `memstore`, serviço: register, verify, resend, login, logout, logout-all, refresh rotativo com reuso, me, forgot/reset, change password, sessões (listar/revogar), sudo; limiter em memória; LogMailer; handlers JSON; guard cookie + bearer; JWKS. | Endpoints da 7.1 exceto MFA/passkey/OAuth/magic link; testes unitários + HTTP. | 5 |
| **F2 — Persistência e produção** | `store/sql` (BLinq + migrations goose), `limiter/redis`, SMTP + templates en/pt-BR, eventos via `AfterCommit`, auditoria opcional, OTEL, troca de e-mail, exclusão de conta. | Testes de integração com Postgres e Redis/Valkey reais (variáveis `NITRO_TEST_*`). | 4 |
| **F3 — Autorização** | `authz`: Define/Roles/curingas, `Can`/`CanAny`, `ResourceGuard`, políticas, `Subject`, papéis por tenant, `tenant/switch`, papéis em banco, cache com `authz_version`, validação no boot. | Guia `authorization.md`; exemplo com 3 papéis e política de dono. | 4 |
| **F4 — MFA** | TOTP (anti-replay, cifrado), códigos de recuperação, challenge de login, MFA obrigatório por papel, alertas por e-mail. | Fluxo completo + testes de replay/força bruta. | 2,5 |
| **F5 — CLI, exemplo e docs** | `nitrogen install identity`, reconhecimento no `openapi`, `examples/v1/identity`, guias en + pt, atualização de `AGENTS.md`/`AI.md`/PLAYBOOK, checklist ASVS. | App gerado 100 % pela CLI passa nos testes. | 3 |
| **F6 — Extensões** | Passkeys (`passkey/`), magic link/OTP por e-mail, OAuth social vinculado (`auth_identities`), `authz/casbin`, `identity/orgs` + API keys (portados do pgharbor), HIBP. | Submódulos opcionais. | 6–8 |
| **F7 — Release** | Tags por módulo (`identity/v2.4.0`, `identity/store/sql/v2.4.0`, …) seguindo `RELEASING.md`; notas de migração. | Release v2.4.0. | 0,5 |

Total núcleo (F0–F5 + F7): **~19,5 dias**; extensões (F6): +6 a 8 dias.

**Pós-release (opcional, decidir depois):** migrar `pgharbor/modules/auth` para usar o núcleo `identity` no
login/sessões/MFA (mantendo SCIM, SAML, OAuth server, device grant e organizações próprios). Requer migração
de dados `accounts`→`auth_accounts` (ou prefixo configurável apontando para as tabelas atuais) e troca do JWT
HS256 compartilhado por JWKS — plano separado.

---

## 12. Estratégia de testes

| Nível | O que cobre |
|-------|-------------|
| Unidade (domínio) | Normalização de e-mail, política de senha, TOTP (vetores RFC 6238), códigos de recuperação, hash de token, rotação/reuso de refresh, timeouts, curingas de permissão. |
| Serviço (memstore + relógio falso + mailer de captura) | Todos os fluxos da 7.1, incluindo caminhos de erro; tabela de transições de sessão. |
| HTTP (servidor real) | Status/`code`, cookies (`__Host-`, `Secure`, `HttpOnly`), CSRF, `Retry-After`, `ResourceGuard` por método. |
| Segurança | Enumeração (corpo e status idênticos; tempo dentro de tolerância), reuso de refresh revoga família, logout invalida bearer em ≤ TTL do cache, replay de TOTP, token usado duas vezes, troca de e-mail sem sudo, IDOR entre tenants, permissão inexistente no boot. |
| Integração | Postgres (store SQL + migrations up/down), Redis e Valkey (limiter), concorrência (`-race`) em consumo de token e rotação de refresh. |
| Fuzz | Parsing de tokens, cookies e códigos MFA. |
| Contrato | `identity/contract_test.go` no estilo de `pkg/coc_contract_test.go`, fixando os padrões (TTL, cookie, prefixo, códigos de erro). |
| E2E CLI | `nitrogen new` + `install identity` + `go test` no app gerado (padrão de `e2e_scaffold_build_test.go`). |

Meta de cobertura do módulo: ≥ 85 % nos pacotes de domínio/serviço.

---

## 13. Compatibilidade e migração

- `nitro.NewAuth` + `app.AuthRoutes` **permanecem** como caminho mínimo; a documentação passa a indicar `identity` para apps com usuários reais.
- Nenhuma mudança de API em `pkg/`, `domain/`, `usecases/` nas fases F0–F5. Exceção possível: 8.6, em PR separado.
- Tokens emitidos por `AuthRoutes` não são aceitos por `identity` (issuers distintos); guia de migração para quem quiser trocar.
- Prefixo de tabelas configurável permite adotar o módulo em bases existentes.

---

## 14. Riscos

| Risco | Mitigação |
|-------|-----------|
| Escopo grande (auth + authz) atrasar o núcleo | Fases independentes; F1 + F2 já entregam valor; extensões opcionais. |
| Consulta de sessão por requisição (bearer) custar latência | Cache de 15 s por `sid`; desligável; métricas OTEL. |
| Dependências pesadas no núcleo | Submódulos para pgx, redis, webauthn, casbin. |
| Divergência com convenções do go-nitro | Teste de contrato + revisão contra `AGENTS.md`; scaffold pela CLI. |
| Falhas de segurança sutis | Testes de segurança dedicados, checklist ASVS, `/security-review` antes do release, reaproveitar os achados do pentest do pgharbor. |
| E-mail não entregue bloquear cadastro | `RequireVerifiedEmail` configurável; LogMailer em dev; reenvio com limite. |

---

## 15. Decisões em aberto

| # | Decisão | Aprovado |
|---|---------|--------------|
| D1 | Onde vive o código | **Módulo novo `identity/` dentro do go-nitro** (versionado e liberado junto), em vez de repositório separado. |
| D2 | Dono da tabela de usuários | **Módulo é dono de `auth_accounts`**; o app liga o perfil via `OnSignUp`. Alternativa: adaptador para o modelo `User` do app (mais flexível, mais complexo). |
| D3 | Modo de sessão padrão | **Ambos**: cookie para navegador e bearer + refresh para API/mobile, sobre a mesma tabela de sessões. |
| D4 | Hash de senha padrão | **argon2id**, com bcrypt aceito para legado. |
| D5 | Papéis | **Em código por padrão**, com opção de papéis em banco por tenant. |
| D6 | Organizações/API keys/OAuth server/SCIM/SAML do pgharbor | Organizações e API keys como extensão F6; SCIM, SAML, OAuth server e device grant **fora do escopo**. |
| D7 | Atualizar pgharbor para go-nitro v2.3.0 agora | Sim, como tarefa separada antes de qualquer migração do pgharbor para `identity`. |

---

## Fontes consultadas

- Código: `go-nitro` (`pkg/auth_builder.go`, `pkg/session_login.go`, `usecases/auth.go`, `domain/auth.go`, `adapters/auth/*`, `docs/guide/authentication.md`); `pgharbor/modules/auth` (`internal/usecase/identity/*`, `internal/domain/account/*`, `internal/adapter/tokens`, `pkg/access`, `migrations/*`), `pgharbor/apps/kit/src/server`, `pgharbor/services/go/platform/orgauth`.
- Authboss: <https://pkg.go.dev/github.com/aarondl/authboss/v3/otp/twofactor>
- PocketBase: <https://pocketbase.io/docs/authentication/>
- Ory Kratos: <https://github.com/ory/kratos>
- Fiber v3 (sessão, CSRF, keyauth): <https://docs.gofiber.io/blog/fiber-v3-security-middleware-stack>, <https://docs.gofiber.io/middleware/keyauth>
- Rails 8 authentication: <https://bigbinary.com/blog/rails-8-introduces-a-basic-authentication-generator>
- Comparativos de autorização (Casbin, OpenFGA, SpiceDB, Cerbos, Permify, Oso): <https://startwithidentity.com/articles/top-7-open-source-authorization-tools/>, <https://www.cerbos.dev/cerbos-vs-openfga>, <https://devtoollab.com/blog/best-authorization-permissions-tools>
- Padrões: OWASP ASVS 5.0 (V6, V7, V8), OWASP Password Storage Cheat Sheet, NIST SP 800-63B-4.
