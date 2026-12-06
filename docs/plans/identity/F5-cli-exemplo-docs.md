# F5 — CLI, exemplo e documentação

## Entregas

- [x] `nitrogen install identity`: variáveis `IDENTITY_*`/`SMTP_URL` nos `.env*`, campos de config, wiring em `main` (`identity.New` + `Mount` + `SetDefaultResourceMiddleware`), arquivo de papéis/permissões de exemplo e migrations.
- [x] Teste e2e da CLI: `new` → `install postgresql` → `install identity` → `go build/vet/test` do app gerado.
- [x] `nitrogen openapi` reconhece as rotas de `Mount`.
- [x] Exemplo `examples/v1/identity` (memória por padrão, SQLite opcional) com papéis, política de dono e testes.
- [x] Guias `docs/guide/identity.md` e `docs/guide/authorization.md` (+ `docs/pt`), checklist ASVS com o teste que cobre cada item.
- [x] `AGENTS.md`, `AI.md`, `docs/ai/PLAYBOOK*.md`, `docs/guide/authentication.md` e `README.md` apontam para `identity` como caminho padrão de apps com usuários.
- [x] `CHANGELOG.md` (seção Unreleased).

## Notas de implementação

- `nitrogen install identity` (`cmd/nitrogen/install_identity.go`): `IDENTITY_SECRET` aleatório só no `.env`
  (o `.env.example` fica vazio), `Identity identity.Config` no config, `internal/auth/identity.go` +
  `internal/auth/roles.go`, `auth.SetupIdentity(app, cfg[, db])` antes de `handler.Register`. Com engine SQL o
  setup chama `sqlstore.Migrate` no boot (tabela de versões própria, separada das migrations do app) em vez de
  copiar SQL para `migrations/`. Com checkout local (`--nitro-path`) acrescenta `replace` + `require` (o módulo
  ainda não está publicado); senão `go get`. Reexecutar é idempotente. `install <sql>` depois do identity avisa
  como migrar as contas da memória para o banco (o `main.go` SQL é reescrito).
- `Development` não é gerado: `identity.Config` já o liga a partir de `NITRO_ENV`.
- E2E `TestE2E_InstallIdentity`: `new` → `install postgresql` → `install identity` (2×) → tidy/build/vet/test, e
  a variante em memória com `make:scaffold --resource`. Verificado à mão: o app gerado sobe, registra, faz login
  e cria as tabelas `auth_*` no Postgres real.
- `nitrogen routes`/`openapi`: `routes_identity.go` expande `x.Mount(app, "/p")`/`MountAdmin` em arquivos que
  importam `identity/v2`; `TestIdentityRouteTables` lê `identity/http.go` e `admin.go` e falha se a tabela
  divergir.
- Exemplo `examples/v1/identity`: papéis admin (MFA)/editor/viewer, `ResourceGuard`, política de dono em update,
  delete e na command `publish`; testes em memória e SQLite.
- Correções encontradas: (1) commands e queries de Resource não carregavam a requisição no ctx (`pkg`, 2 linhas,
  com teste) — necessário para `authz.AuthorizeContext` em commands; (2) `POST /login/mfa` de um challenge em
  modo cookie não exigia mesma origem (login CSRF), com `TestMFACookieLoginIsSameOrigin`; (3) `doc.go` citava
  `identity.WithRoles`, que não existe.
- Problema pré-existente, fora do escopo: em app `install postgresql` + `make:scaffold --resource`, o teste
  gerado roda a migration Postgres (`CREATE EXTENSION`) no SQLite de teste e falha. Não tem relação com o
  identity; fica registrado para correção no scaffold.
- Checklist ASVS 5.0 no guia, agrupado por capítulo (V6/V7/V8), com o teste que cobre cada item.

## Conclusão

- Status: ✅
- Commit: (este commit)
