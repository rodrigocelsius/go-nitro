# F1 — Núcleo de autenticação

Objetivo: login completo funcionando com store em memória, sem banco, pronto para testes e desenvolvimento.

## Domínio

- [ ] `Account` (id UUID v7, e-mail normalizado, nome, hash, verificação, status, `sessions_since`, versão de autorização).
- [ ] Política de senha configurável (mín. 12, máx. 128 runas, NFKC sem dependência externa: trim + verificação de runas inválidas, sem regra de composição, lista de senhas comuns embutida, gancho `Breached`).
- [ ] Hasher argon2id (m=19 MiB, t=2, p=1) com `NeedsRehash`; verificação de hashes bcrypt legados.
- [ ] Tokens de uso único por finalidade (`verify_email`, `reset_password`, `change_email`, `mfa_challenge`, `magic_link`), 256 bits, guardados como SHA-256, consumo atômico, novos invalidam os anteriores.
- [ ] Sessões (`auth_sessions`): tipo cookie ou token, segredo com hash, refresh rotativo com `prev_secret_hash` e detecção de reuso (com janela de tolerância), timeouts ocioso + absoluto, "lembrar-me", `sudo_until`, user-agent, IP, revogação com motivo.

## Serviço

- [ ] Register (sempre "aceito"; e-mail existente recebe aviso; `RequireVerifiedEmail`).
- [ ] VerifyEmail, ResendVerification.
- [ ] Login (dummy hash, mensagem única, limite por conta + por IP, rehash, sudo de 10 min no login).
- [ ] Logout (sessão atual), LogoutAll (com `keep_current`).
- [ ] Refresh (rotação, reuso → revoga a sessão e emite evento).
- [ ] Me, UpdateMe (nome).
- [ ] ForgotPassword, ResetPassword (revoga sessões, verifica o e-mail).
- [ ] ChangePassword (senha atual, revoga as outras sessões, renova a atual, alerta por e-mail).
- [ ] ChangeEmail + ConfirmEmailChange (exige sudo, alerta ao e-mail antigo).
- [ ] ConfirmPassword (abre sudo).
- [ ] Sessions (listar) e RevokeSession (individual).
- [ ] DeleteAccount (exige sudo + confirmação do e-mail; gancho para o app).
- [ ] Hooks (`OnRegister` na transação; demais após) e eventos tipados.

## HTTP

- [ ] `(*Identity).Mount(app, prefix)` com todas as rotas da seção 7.1 do plano (exceto MFA, passkeys, OAuth e link mágico).
- [ ] `Middleware()` (exige sessão) e `Optional()`: bearer JWT ou cookie; popula `claims`, `user_id`, `email`, `roles`, `tenant_id` — compatível com `c.Claims()`, `c.UserID()`, `RequireRole` e `TenantMiddleware`.
- [ ] Cookie `__Host-` + `Secure` + `HttpOnly` + `SameSite=Lax` (relaxado em desenvolvimento).
- [ ] Proteção CSRF para requisições com cookie: `Sec-Fetch-Site` / `Origin` contra origens confiáveis.
- [ ] Erros com `code` estável (RFC 9457 quando o app usa `ProblemDetails`), `Retry-After` em 429.
- [ ] JWT de acesso (EdDSA por padrão, HS256 opcional) com `sid`, `amr`, `tid`, `azv`; `GET /.well-known/jwks.json`; `Verifier` compatível com `nitro.JWTMiddleware` para outros serviços.
- [ ] Limite por IP nas rotas públicas.

## Infra em memória

- [ ] `NewMemoryStore()` seguro para concorrência.
- [ ] Limiter em memória (janela fixa, limpeza periódica).
- [ ] `LogMailer` (links no log em desenvolvimento) e templates en / pt-BR.

## Testes

- [ ] Unidade: política de senha, hasher, tokens, sessão (rotação/reuso/timeouts).
- [ ] Serviço: todos os fluxos com relógio falso e mailer de captura.
- [ ] HTTP com servidor real: status, `code`, cookies, CSRF, `Retry-After`, middleware.
- [ ] Segurança: enumeração (mesma resposta), reuso de refresh, logout invalida bearer, token usado duas vezes, troca de e-mail sem sudo.

## Conclusão

- Status: ⬜
- Commit: —
