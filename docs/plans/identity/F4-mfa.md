# F4 — MFA (TOTP + códigos de recuperação)

## Entregas

- [x] Pacote `identity/otp`: TOTP RFC 6238 (SHA-1, 6 dígitos, 30 s, ±1 passo), URI `otpauth://`, verificação que devolve o passo (anti-replay), códigos de recuperação `xxxxx-xxxxx` com hash.
- [x] Segredo TOTP cifrado com AES-256-GCM (chave derivada do `IDENTITY_SECRET` por HKDF).
- [x] Login com MFA: senha correta → `{mfa_required, challenge}`; `POST {prefix}/login/mfa` com TOTP ou código de recuperação; limite de falhas próprio.
- [x] `GET {prefix}/mfa`, `POST {prefix}/mfa/totp` (inicia), `POST {prefix}/mfa/totp/confirm` (ativa, devolve códigos uma vez), `DELETE {prefix}/mfa/totp` (sudo + código), `POST {prefix}/mfa/recovery-codes` (sudo + código).
- [x] Ativar/desativar MFA revoga as outras sessões e envia alerta.
- [x] `amr` inclui `otp`; `Config.MFARequiredRoles`: esses papéis só valem em sessão com MFA; `authz.RequireMFA()`.
- [x] Store: `UseRecoveryCode`, `AdvanceMFAStep` atômicos (memória e SQL).

## Testes

- [x] Vetores da RFC 6238; replay do mesmo código; deriva de relógio; código de recuperação usado duas vezes; força bruta → 429; papel exigindo MFA sem MFA.

## Notas de implementação

- `identity/otp` não depende de armazenamento: `Verify` devolve o passo e recusa passos ≤ ao último; o identity grava
  com `Store.AdvanceMFAStep` (compare-and-set), então o mesmo código vale uma vez também entre réplicas (teste com 12
  logins concorrentes → 1 sucesso). Códigos de recuperação em base32 Crockford (`xxxxx-xxxxx`, 50 bits), normalizados
  (caixa, espaços, `i/l→1`, `o→0`) e guardados como HMAC-SHA256 com chave derivada.
- Segredo TOTP selado com AES-256-GCM (chave HKDF `mfa-totp`), com o id da conta como dado associado: o valor não
  serve em outra conta. Trocar `IDENTITY_SECRET` invalida os segredos selados (documentar na F5).
- Challenge de login sem estado: payload assinado com HMAC (`mfa-challenge`), TTL `MFAChallengeTTL` (5 min), inválido
  depois de `SessionsSince` mudar. `Login` devolve `*identity.MFAChallenge` (erro 401 `MFA_REQUIRED` com `challenge` e
  `methods`; `errors.Is(err, ErrMFARequired)`).
- O setup também é sem estado: `setup_token` é o segredo selado (`mfa-setup`) com validade de 15 min; um código errado na
  confirmação não obriga a recomeçar.
- Falhas de código contam por conta (`MFAMaxFailures`, padrão 5 por `LoginFailureWindow`), separadas das de senha.
- Correção de concorrência: `Store.UpdateAccount` não grava mais `AuthzVersion` nem `MFALastStep` (só a troca de
  papéis e `AdvanceMFAStep` os movem), para uma cópia antiga da conta (ex.: login concorrente) não rebobinar a versão
  de autorização nem reabrir um replay. Coberto na `StoreSuite`.
- `Config.MFARequiredRoles` (`IDENTITY_MFA_REQUIRED_ROLES`) soma-se a `authz.MFARoles`; recovery code entra no `amr`
  como `mfa`, TOTP como `otp`.
- Ativar/desativar revoga as outras sessões (`mfa_changed`) e envia e-mail; uso de código de recuperação também avisa.

## Conclusão

- Status: ✅
- Commit: (este commit)
