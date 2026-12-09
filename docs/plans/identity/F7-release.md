# F7 — Release

## Entregas

- [x] Revisão de segurança final do diff completo do módulo.
- [x] `CHANGELOG.md`: mover `identity` de Unreleased para a versão.
- [x] Notas de migração (`AuthRoutes` → `identity`).
- [ ] Tags por módulo seguindo `RELEASING.md` (`identity/v2.4.0`, `identity/sqlstore/v2.4.0`, …) — **somente com confirmação explícita**, porque tags publicadas ficam no proxy de módulos do Go para sempre.

Notas: revisão do diff do módulo com foco no que entrou na F6 (o restante foi revisado fase a fase, com a tabela
ASVS do guia). Achados corrigidos neste commit: o `*APIKey` em cache era compartilhado entre requisições e
`AuthenticateAPIKey` alterava `LastUsedAt` sem lock (corrida com a mesma chave em paralelo; agora o cache decide
o "touch" sob o mutex e nunca muda a chave); `account()`/`currentSession()` passam a recusar explicitamente um
principal de API key (`SESSION_REQUIRED`) em vez de depender de o id vazio não existir. Conferidos: comparações
de segredos em tempo constante (estado OAuth, PKCE, hashes, MAC do desafio MFA), segredos só como SHA-256/HMAC,
campos sensíveis fora do JSON (`json:"-"`), cookies `HttpOnly`/`SameSite=Lax`/`Secure`, redirecionamento OAuth
restrito ao `AppURL`, nenhum log com token/senha/código. Versão em lockstep (`RELEASING.md`): requires internos e
`frameworkVersion` em `v2.4.0`; o `go.sum` da CLI é fechado pelo `release.sh` depois das tags. Notas de migração em
`docs/guide/identity.md` (en/pt), com `TestImportedBcryptAccount` cobrindo a importação com hash bcrypt.

## Conclusão

- Status: ⏳ tudo pronto; tags aguardando confirmação explícita
- Commit: (este commit)
