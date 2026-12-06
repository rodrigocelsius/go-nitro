# F0 — Preparação

Objetivo: o módulo existe, compila, entra no CI e tem as decisões registradas.

## Entregas

- [x] Pasta de fases `docs/plans/identity/` com o plano geral e um arquivo por fase.
- [x] Módulo `identity/` (`github.com/rodrigocelsius/go-nitro/identity/v2`, Go 1.26) com `replace` para os módulos locais, como os demais módulos do repositório.
- [x] `identity/doc.go` descrevendo o escopo e o mapa de pacotes.
- [x] ADR curta `identity/ADR.md`: módulo separado, modelo de sessão (cookie + bearer sobre `auth_sessions`), argon2id, papéis em código.
- [x] `replace` do módulo no `go.mod` guarda-chuva da raiz.
- [x] `go vet ./...` e `go test -race ./...` em `identity/` verdes (o CI descobre o módulo sozinho).

## Mapa de pacotes (alvo)

| Caminho | Tipo | Conteúdo |
|---------|------|----------|
| `identity` | pacote | `Identity`, `Config`, serviço (fluxos), HTTP (`Mount`, `Middleware`), store em memória, limiter em memória, argon2id, JWT EdDSA/HS256 + JWKS, mailer de log + SMTP, eventos |
| `identity/authz` | pacote | permissões, papéis, políticas, middlewares (F3) |
| `identity/otp` | pacote | TOTP RFC 6238 e códigos de recuperação (F4) |
| `identity/identitytest` | pacote | relógio falso, mailer de captura, cliente de teste |
| `identity/sqlstore` | submódulo | store BLinq + migrations goose (F2) |
| `identity/redislimiter` | submódulo | limiter Redis/Valkey (F2) |
| `identity/passkey` | submódulo | WebAuthn (F6) |
| `identity/authz/casbinauthz` | submódulo | `Authorizer` sobre Casbin (F6) |

## Conclusão

- Status: ✅
- Commit: `aa734fc`
