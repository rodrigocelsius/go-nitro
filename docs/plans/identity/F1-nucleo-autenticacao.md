# F1 — Núcleo de autenticação

Objetivo: login completo funcionando com store em memória, sem banco, pronto para testes e desenvolvimento.

## Domínio

- [x] `Account` (id UUID v7, e-mail normalizado, nome, hash, verificação, status, `sessions_since`, versão de autorização).
- [x] Política de senha configurável (mín. 12, máx. 128 runas, NFKC sem dependência externa: trim + verificação de runas inválidas, sem regra de composição, lista de senhas comuns embutida, gancho `Breached`).
- [x] Hasher argon2id (m=19 MiB, t=2, p=1) com `NeedsRehash`; verificação de hashes bcrypt legados.
- [x] Tokens de uso único por finalidade (`verify_email`, `reset_password`, `change_email`, `mfa_challenge`, `magic_link`), 256 bits, guardados como SHA-256, consumo atômico, novos invalidam os anteriores.
- [x] Sessões (`auth_sessions`): tipo cookie ou token, segredo com hash, refresh rotativo com `prev_secret_hash` e detecção de reuso (com janela de tolerância), timeouts ocioso + absoluto, "lembrar-me", `sudo_until`, user-agent, IP, revogação com motivo.

## Serviço

- [x] Register (sempre "aceito"; e-mail existente recebe aviso; `RequireVerifiedEmail`).
- [x] VerifyEmail, ResendVerification.
- [x] Login (dummy hash, mensagem única, limite por conta + por IP, rehash, sudo de 10 min no login).
- [x] Logout (sessão atual), LogoutAll (com `keep_current`).
- [x] Refresh (rotação, reuso → revoga a sessão e emite evento).
- [x] Me, UpdateMe (nome).
- [x] ForgotPassword, ResetPassword (revoga sessões, verifica o e-mail).
- [x] ChangePassword (senha atual, revoga as outras sessões, renova a atual, alerta por e-mail).
- [x] ChangeEmail + ConfirmEmailChange (exige sudo, alerta ao e-mail antigo).
- [x] ConfirmPassword (abre sudo).
- [x] Sessions (listar) e RevokeSession (individual).
- [x] DeleteAccount (exige sudo + confirmação do e-mail; gancho para o app).
- [x] Hooks (`OnRegister` na transação; demais após) e eventos tipados.

## HTTP

- [x] `(*Identity).Mount(app, prefix)` com todas as rotas da seção 7.1 do plano (exceto MFA, passkeys, OAuth e link mágico).
- [x] `Middleware()` (exige sessão) e `Optional()`: bearer JWT ou cookie; popula `claims`, `user_id`, `email`, `roles`, `tenant_id` — compatível com `c.Claims()`, `c.UserID()`, `RequireRole` e `TenantMiddleware`.
- [x] Cookie `__Host-` + `Secure` + `HttpOnly` + `SameSite=Lax` (relaxado em desenvolvimento).
- [x] Proteção CSRF para requisições com cookie: `Sec-Fetch-Site` / `Origin` contra origens confiáveis.
- [x] Erros com `code` estável (RFC 9457 quando o app usa `ProblemDetails`), `Retry-After` em 429.
- [x] JWT de acesso (EdDSA por padrão, HS256 opcional) com `sid`, `amr`, `tid`, `azv`; `GET /.well-known/jwks.json`; `Verifier` compatível com `nitro.JWTMiddleware` para outros serviços.
- [x] Limite por IP nas rotas públicas.

## Infra em memória

- [x] `NewMemoryStore()` seguro para concorrência.
- [x] Limiter em memória (janela fixa, limpeza periódica).
- [x] `LogMailer` (links no log em desenvolvimento) e templates en / pt-BR.

## Testes

- [x] Unidade: política de senha, hasher, tokens, sessão (rotação/reuso/timeouts).
- [x] Serviço: todos os fluxos com relógio falso e mailer de captura.
- [x] HTTP com servidor real: status, `code`, cookies, CSRF, `Retry-After`, middleware.
- [x] Segurança: enumeração (mesma resposta), reuso de refresh, logout invalida bearer, token usado duas vezes, troca de e-mail sem sudo.

## Notas de implementação

- `RequireVerifiedEmail` virou `SkipEmailVerification` (valor zero = seguro), assim como `DisableSessionCheck`:
  `identity.Config{Secret: s}` já é a configuração de produção.
- Tokens de sessão e de refresh têm o formato `<sid>.<segredo>`; só o SHA-256 do segredo fica no store.
- Rotação de refresh com bloqueio otimista (`Session.Version`): em refresh concorrente só um vence; quem perde dentro de
  `RefreshReuseGrace` (10 s) recebe `TOKEN_INVALID` sem derrubar a sessão; reuso depois da janela revoga a sessão.
- Modo da sessão no login: campo `mode` (`cookie`/`token`); sem ele, requisições com `Sec-Fetch-Site` (navegador)
  recebem cookie e as demais recebem tokens.
- E-mails são enviados depois do commit, em segundo plano (`Identity.Flush` aguarda), para que o tempo de resposta
  não revele se a conta existe; há limite por endereço (`MailPerAddress`).
- `MemoryStore.InTx` desfaz as escritas no rollback e executa `nitro.AfterCommit` no commit.
- `VerifierConfig.Now` permite verificar tokens emitidos com relógio falso (testes).
- Cobertura do pacote `identity`: 86,3 %.

## Conclusão

- Status: ✅
- Commit: (ver README)
