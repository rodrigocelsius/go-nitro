# F4 — MFA (TOTP + códigos de recuperação)

## Entregas

- [ ] Pacote `identity/otp`: TOTP RFC 6238 (SHA-1, 6 dígitos, 30 s, ±1 passo), URI `otpauth://`, verificação que devolve o passo (anti-replay), códigos de recuperação `xxxxx-xxxxx` com hash.
- [ ] Segredo TOTP cifrado com AES-256-GCM (chave derivada do `IDENTITY_SECRET` por HKDF).
- [ ] Login com MFA: senha correta → `{mfa_required, challenge}`; `POST {prefix}/login/mfa` com TOTP ou código de recuperação; limite de falhas próprio.
- [ ] `GET {prefix}/mfa`, `POST {prefix}/mfa/totp` (inicia), `POST {prefix}/mfa/totp/confirm` (ativa, devolve códigos uma vez), `DELETE {prefix}/mfa/totp` (sudo + código), `POST {prefix}/mfa/recovery-codes` (sudo + código).
- [ ] Ativar/desativar MFA revoga as outras sessões e envia alerta.
- [ ] `amr` inclui `otp`; `Config.MFARequiredRoles`: esses papéis só valem em sessão com MFA; `authz.RequireMFA()`.
- [ ] Store: `UseRecoveryCode`, `AdvanceMFAStep` atômicos (memória e SQL).

## Testes

- [ ] Vetores da RFC 6238; replay do mesmo código; deriva de relógio; código de recuperação usado duas vezes; força bruta → 429; papel exigindo MFA sem MFA.

## Conclusão

- Status: ⬜
- Commit: —
