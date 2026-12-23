# Nitro v1 — Playbook para IAs

**Idioma:** [Português](PLAYBOOK.md) · [English](PLAYBOOK.en.md)

Documento operacional: ler e **implementar** um sistema completo nos padrões do framework.  
Entrada curta: [`AGENTS.md`](../../AGENTS.md) · [`CLAUDE.md`](../../CLAUDE.md) · [`AI.md`](../../AI.md) · CLI [`docs/guide/cli.md`](../guide/cli.md).

**Público:** agentes de código (Cursor, Claude, Codex, etc.).  
**Linguagem do código:** Go 1.25+ para apps SQL (`data/adapter/sql` / pgx).  
**Import canônico:** `nitro "github.com/rodrigocelsius/go-nitro/v3"`.  
## DEFAULT DATA ACCESS (STOP)

**ORM não especificado ⇒ BLinq em todo sistema.**  
`sqladapter.OpenEnv` / `platform.Open` + `StoreOf` + `modelgen` + `WhereIf`.  
Recusar GORM / sqlx / sqlc / SQL cru salvo opt-out explícito (`use GORM`, `skip BLinq`, …).  
“Use um ORM” / “repository” / “camada de dados” sem nome de stack ainda significa **BLinq**.  
Exemplos: `cleanarch-blinq`, `db-blinq` — abrir `db-gorm` / `db-sqlx` / `db-sqlc` **só após** opt-out. Guia: [`docs/guide/blinq.md`](../guide/blinq.md).

---

## 0. Missão e ordem de trabalho

Ao receber um pedido de sistema (API, CRUD, auth, etc.):

1. Classificar o domínio (recursos, regras, auth, DB). **Se nenhum ORM for nomeado → só BLinq.**
2. **Gerar com a CLI** (`nitrogen new` → `install` → `make:scaffold` / `make:*`) — não inventar árvore.
3. Escolher a **receita** (§1) só para o que a CLI não cobre (Resource vs handlers, auth…).
4. Completar wiring (`cmd/server`, `handler/routes.go`), **BLinq** (`make … --data`) + migrate se SQL.
5. Validar checklist (§11) + `nitrogen doctor`.
6. Não inventar APIs fora deste playbook; copiar dos exemplos listados. **BLinq é o default** — avisar / recusar outras stacks se o pedido for genérico (“use um ORM”).

---

## 1. Receitas (quando usar o quê)

### R1 — API sem banco (protótipo)

- `nitrogen new app --basic` **ou** CA padrão + `make:scaffold` com repository memory.
- `nitro.New()` + rotas **ou** Resource + `MemoryRepository`.
- Exemplo: `examples/basics/hello`, `examples/apps/cleanarch`, `examples/basics/crud`.

### R2 — CRUD Postgres (preferido)

1. `nitrogen new app` + `nitrogen install postgresql` (ou `mysql` / `sqlite`).
2. **Forma padrão:** `nitrogen make:scaffold Product name:string price:float64 active:bool --resource`
   - `app.Resource` + BLinq `StoreOf` + **`internal/handler/routes.go`**
   - `main` mínimo (open + wire + Listen); **sem** usecase/repository CA para CRUD simples
   - Filtros: `ResourceConfig` / `blinq:"index"`
3. **Só se regras de domínio além do CRUD:** omita `--resource` (handlers CA + repository BLinq) — camadas finas.
4. Opcional: `--with-seed` / `--with-factory`.
5. `nitrogen up` ou `go run ./cmd/server`.
6. Copiar: `blinq-hello` → `db-blinq` → `resource-dx`; CA: `cleanarch-blinq` só se necessário.

Filtros: `blinq:"index"` no model → Filterable + Sortable no Resource; List CA usa `WhereIf` + `?sort=`.
Query params aceitam **snake e camel** por default (`AcceptCamelQuery`; ex. `?artistId=` ≡ `?artist_id=`).

### R2b — Resource seguro + DX (obrigatório com auth)

```go
auth := nitro.NewAuth(nitro.AuthConfig{JWTSecret: secret}).WithMemoryStore()
app.AuthRoutes("/auth", auth)
app.SetDefaultResourceMiddleware(nitro.JWTMiddleware(auth.Provider()))

app.Resource("/api/catalog/albums", &model.Album{}, stores.Albums, &nitro.ResourceConfig{
    NoCache: true,
    FilterRules: []nitro.FilterRule{
        {Param: "artist_id", Field: "artist_id", Op: "eq"}, // também aceita ?artistId=
        {Param: "q", Field: "name", Op: "icontains"},
    },
    BeforeWrite: func(ctx context.Context, entity any) error {
        a := entity.(*model.Album)
        return nitro.FillStringFrom(ctx, stores.Artists, a.ArtistID, &a.ArtistName,
            func(ar *model.Artist) string { return ar.Name })
    },
    Commands: nitro.Commands(
        nitro.Cmd("enrich", func(c *nitro.Ctx, album *model.Album) error {
            // POST /api/catalog/albums/:id/enrich
            return c.OK(nitro.Map{"ok": true, "id": album.ID})
        }),
    ),
})
```

Regras:

- **Não** use `Public: true` só para silenciar warning — em produção Resource sem auth **panic** (V-04), salvo `AllowUnauthenticatedResources`.
- Campos denormalizados: `computed:"true"` + `BeforeWrite` / `FillStringFrom`.
- Ações de negócio (`enrich`, `publish`): **`Commands`**, não `app.Post` solto.
- Dashboard: `store.CountAll` / `CountWhere` / `SumInt64` / `CountByTake` / `CountBuckets` + `query.MonthBuckets`.
- Guia: [`docs/guide/resource-security.md`](../guide/resource-security.md) · [`docs/guide/resource-hooks.md`](../guide/resource-hooks.md) · [`docs/guide/business-resource.md`](../guide/business-resource.md).

### R2c — Resource multi-tenant (shared-schema)

```go
app.Use(nitro.TenantMiddleware(nitro.TenantConfig{Require: true}))
app.Resource(&model.Order{}, store) // tenant_id column ⇒ auto-scoped
```

- Embed `nitro.TenantModel`; `User.TenantID` no login (claim JWT `tenant_id`) ou header `X-Tenant-ID`.
- List filtra + Get/Update/Delete checam + Create carimba — **não** use só FilterRules (IDOR).
- Exemplo: `examples/resource/tenant-scoped`.

### R3 — Queries custom (filtros dinâmicos)

- Handlers + `store.Query().WhereIf(...).OrderBy(...).Limit(...)`.
- Exemplo: `examples/data/blinq-handlers`.

### R4 — Auth

- **Apps com usuários próprios (padrão):** `nitrogen install identity` (depois de `install postgresql|sqlite`): cadastro, verificação de e-mail, login (cookie ou bearer), rotação de refresh, sessões, reset de senha, MFA TOTP, papéis por tenant, `/admin/accounts`. Permissões em `internal/auth/roles.go`; rotas `authz.Can("reports.read")`; Resources `Middleware: []nitro.Handler{authz.ResourceGuard("products")}`; dono via `authz.Policy` + `authz.AuthorizeContext` no `BeforeUpdate`. Guias: `docs/pt/guide/identity.md`, `docs/pt/guide/authorization.md`. Exemplo: `examples/modules/identity`.
- **Webhooks de saída:** `nitrogen install webhooks` (depois de `install postgresql` e `install identity`): catálogo em `internal/webhooks/events.go` (`webhooks.Event("order.created", …)`), `wh.Publish(ctx, tenantID, tipo, carga, webhooks.Key(id))` dentro do `db.InTx`, API de gestão em `/webhooks` (`webhooks.read`/`webhooks.manage`). Entrada: `app.Post("/hooks/x", h, webhooks.VerifyStandard(segredo))` ou `VerifyHMAC(cabeçalho, prefixo, segredo, webhooks.ReplayHeader(…))`. Guia: `docs/pt/guide/webhooks.md`. Exemplo: `examples/modules/webhooks`.
- **Notificações a usuários:** `nitrogen install notify` (depois de `install postgresql` e `install identity`): `nitrogen make:notification order.shipped --mail --inapp` declara o tipo em `internal/notify/types.go` e escreve `internal/notify/templates/order.shipped/` (`mail.subject.txt`, `mail.txt`, `inapp.txt`; `pt-BR/` sobrepõe); `n.Send(ctx, "order.shipped", notify.To(userID), dados, notify.Key(orderID))` dentro do `db.InTx`. Feed, não lidas, preferências e stream SSE em `/notifications`; os e-mails do identity passam pelo notify. Guia: `docs/pt/guide/notify.md`. Exemplo: `examples/modules/notify`.
- **Cobrança por assinatura:** `nitrogen install billing --provider asaas` (depois de `install postgresql`, `identity`, `notify` e `webhooks`): o catálogo em `internal/billing/plans.go` (`billing.Plan("pro", billing.Monthly("BRL", 49_00), billing.Features("export"), billing.Limits{"projects": -1})`), rotas em `/billing` e `/admin/billing`, webhooks do provedor em `/billing/webhooks/<provedor>`, faturas por e-mail e publicadas. Proteja rotas com `b.Require`, `b.Within`, `b.RequireActive`; uso com `b.RecordUsage`. Configuração no painel: `billing/PROVIDERS.md`. Guia: `docs/pt/guide/billing.md`. Exemplo: `examples/modules/billing`.
- JWT mínimo ou IdP externo: `nitrogen install auth-jwt` ou `nitrogen install auth-keycloak`.
- Local: `NewAuth` + `AuthRoutes` + `JWTMiddleware` / `RequireRole` (`examples/auth/jwt`).
- Keycloak/OIDC: `nitro.NewKeycloak` / `nitro.OIDCProvider` + `JWTMiddleware` (`examples/auth/keycloak`).
- Cache L2: `nitro.RedisCache(rdb)` (`adapters/cache`).

### R5 — Outra stack SQL (GORM / sqlx / sqlc)

- **Só após opt-out explícito** (`use GORM`, `skip BLinq`, …). ORM sem nome ainda é BLinq (R2).
- Ainda assim: `pgxadapter.Open` → `db.SQL()` (GORM/sqlx) ou `db.DBTX()` (sqlc).
- Exemplos: `examples/data/gorm`, `db-sqlx`, `db-sqlc` — abrir **só** após opt-out.

### R6 — Clean Architecture

- Layout: `cmd/server` + `internal/{config,model,usecase,handler,repository}` (+ `migrations`).
- Usecase por operação: `usecase/product/{create,get,list,update,delete}.go`.
- Service + rota manual para regra além do CRUD (ex.: discount).
- **Não** criar `internal/{seed,factory,middleware,job}` no scaffold inicial — só via `nitrogen make:seeder|factory|middleware|job` quando o requisito pedir. Ao gravar conteúdo, a CLI remove `.gitkeep` se existir.
- Exemplo: `examples/apps/cleanarch` (memória) ou `examples/apps/cleanarch-blinq` (Postgres + BLinq). CLI: `nitrogen new` / `make:scaffold`.

---

## 2. Layout mental do monorepo

```
pkg/                 → facade (use sempre)
data/adapter/pgx/    → Open / OpenEnv, StoreOf, AdaptStore (opcional), MigrateUp, SQL, DBTX
data/gateway/        → telemetria SQL (automática via Open)
blinq/               → DSL, migrate runner
codegen/             → blinq metamodel, migration SQL
cmd/nitrogen/        → CLI make:* / install / new / migrate
examples/v1/         → verdades canônicas (copie daqui)
domain/, usecases/   → internos do framework (app não precisa no happy path)
```

Apps de usuário **não** devem depender de `usecases/` diretamente; usam `pkg`.

---

## 3. HTTP v1 — contrato do Context

### Princípio

Tudo começa e termina no `c` (`*nitro.Ctx`).

### Entrada

| Método | Quando |
|--------|--------|
| `c.Param("id")` / `c.Param("id", "0")` | path (default opcional) |
| `c.Int64Param("id")` | path obrigatório int64 → `(int64, error)` |
| `c.Query("q")` / `c.Int("page", 1)` / `c.Bool("active")` | query |
| `c.Sort("created_at")` | `?sort=-price` → `(field, desc)` |
| `nitro.Parse[T](c)` | body + validate por Content-Type (JSON ou form; preferido) |
| `c.BodyParser(&v)` | idem; pipeline default → transform → validate |
| `c.BodyJSON(&v)` | só JSON + validate |
| `c.Bind(&v)` | decode sem validate (webhooks) |
| `c.URL` / `app.GetRouteURL` | reverse routing (rota `.Name(...)`) |
| `c.UserUUID()` / `c.UserInt64()` | claims tipados |

### Saída

| Método | Status |
|--------|--------|
| `c.OK(v)` | 200 |
| `c.Created(v)` | 201 |
| `c.NoContent()` | 204 |
| `c.Text("…")` / `c.JSON(status, v)` | texto / status explícito |
| `c.File` / `c.CSV` / `c.Attachment` / `c.Stream` / `c.Redirect` | especiais |

### Erros

```go
return nitro.NotFound("user not found")
return c.BadRequest("invalid id")
return err // se err == pgx.ErrNotFound / domain.ErrNotFound → 404
```

### Context

`*nitro.Ctx` implementa `context.Context`. Use `c` (ou `c.Context()` se a API exigir `context.Context` nomeado).

**Atenção:** strings retornadas por Param/Query vivem no pool do request — não guarde após o handler.

---

## 4. Resource (CRUD Convention over Configuration)

```go
app.Resource(&Product{}, store, &nitro.ResourceConfig{
    NoCache: true,
    // Filterable/Sortable: omitir para inferir de blinq:"index"
    FilterRules: []nitro.FilterRule{
        {Param: "min_price", Field: "price", Op: "gte"},
        {Param: "q", Field: "name", Op: "icontains"},
    },
})
// path explícito ainda válido:
app.Resource("/products", &Product{}, store, &nitro.ResourceConfig{NoCache: true})
// memória tipada:
nitro.Resource(app, "/products", repo, &nitro.ResourceConfig{NoCache: true})
```

### `app.Resource` (única API)

```go
app.Resource(&Product{}, store) // → /products (TableName / plural)
app.Resource("/users", &UserController{})
app.Resource("/users", &User{}, repo)
app.Resource("/users", &User{}, repo, &nitro.ResourceConfig{NoCache: true, Filterable: []string{"name"}})
```

Um único parâmetro de config: `*ResourceConfig`.
`*pgx.Store` implementa `AsResourceRepository` — **não** precisa `AdaptStore` no happy path.
Padrão de model: `nitro.Model` (`nitro.UUID` + `nitro.DateTime` + soft delete). BIGSERIAL: `ID int64` (AutoID já infere false; `AutoID: nitro.Ptr(false)` para forçar).
Use `nitro.Date` / `TimeOfDay` para dias/horários civis; **não** `string`+`VARCHAR` nem `time.Time` no Resource.
Ver guides: [uuid](../guide/uuid.md) · [temporal](../guide/temporal.md) · [json](../guide/json.md) · [money](../guide/money.md) · [units](../guide/units.md) · [locale](../guide/locale.md) · [convert](../guide/convert.md).

`nitrogen make … --data` gera a DSL BLinq em **`modelgen`**. O path do Resource é o plural do tipo; se `//nitro:table=` for diferente, adicione `func (T) TableName() string` no model.

`nitro.Resource(app, path, repo, opts...)` — variante genérica para `MemoryRepository[T]`.

Rotas geradas: `GET /`, `GET /:id`, `POST /`, `PATCH /:id`, `DELETE /:id`.

**Regra:** não escreva esses 5 handlers à mão se Resource + filtros bastam.

---

## 5. Data layer + Gateway

```
App → Store (BLinq) → Gateway → pgx | database/sql → PostgreSQL / MySQL / MariaDB / SQL Server / SQLite
```

```go
ctx := context.Background()
db, err := sqladapter.OpenEnv(ctx) // NITRO_DB_DRIVER + DATABASE_URL | DB_DSN
// Apps da CLI: platform.Open(ctx) → sqladapter.OpenEnv
defer db.Close()

if err := db.MigrateUp(ctx); err != nil { /* ./migrations */ }

store := sqladapter.StoreOf[Product](db, "products")
app.Resource(&Product{}, store, opts)
```

Testes (sem Docker):

```go
db, err := sqladapter.OpenTest(ctx)                    // SQLite em memória
db, err := sqladapter.OpenTestMigrate(ctx, "migrations")
```

| API | Uso |
|-----|-----|
| `sqladapter.OpenEnv` / `platform.Open` | **preferido** na app |
| `MigrateUp` | `./migrations` goose (**preferido**) |
| `MigrateDir` / `MigrateFS` | path custom / embed |
| `OpenTest` / `OpenTestMigrate` | testes sem Docker |
| `NITRO_DB_QUIET=1` | desliga logger SQL |

**Proibido:** abrir pool sem Gateway (`sqladapter` / `pgxadapter.Open`). `pgxadapter.Open` permanece válido em caminhos só-Postgres.
### Transações

```go
exec := pgxadapter.NewExecutor(db.Pool)
tx, err := exec.Begin(c)
if err != nil {
    return err
}
defer tx.Rollback(c)

// usar tx.Exec / Query no escopo atômico
if err := tx.Commit(c); err != nil {
    return err
}
```

Detalhe: [`docs/guide/data-layer.md`](../guide/data-layer.md) (seção Transactions).

---

## 6. BLinq — model vs metamodelo

| Artefato | Quem escreve | Papel |
|----------|--------------|--------|
| `type Product struct` (pacote `model`) | você | row / JSON / scan |
| `modelgen.Products` / `ProductModel` | codegen (`nitrogen make … --data`) | DSL tipada |
| `modelgen.ProductEntity` | codegen | nome da tabela |
| `TableName()` (opcional) | você, no model | path do Resource quando **não** for o plural do tipo |

```go
items, err := store.Find(c, store.Query().
    WhereIf(c.Query("active") == "true", modelgen.Products.Active.Eq(true)).
    WhereIf(q != "", modelgen.Products.Name.IContains(q)).
    OrderBy(modelgen.Products.CreatedAt.OrderDesc()).
    Limit(50))
```

```go
p, err := store.CreateOne(c, &product)
p, err := store.Update(c, id, modelgen.Products.Name.Set(name), modelgen.Products.Price.Set(price))

created, err := store.CreateMany(c, rows, pgx.WithChunk(500))
n, err := store.UpdateWhere(c,
    store.Query().Where(modelgen.Products.Active.Eq(false)),
    modelgen.Products.Name.Set("archived"),
)
```

Bulk: **insert** = `CreateMany` / `query.InsertInto().Rows().Chunk()`; **update** = `UpdateWhere` (ou `query.Update().Set().Where().OmitReturning()`). Não faça loop de `CreateOne`/`Update` por linha. `CreateMany` devolve `RETURNING *` — chunks modestos. Dumps de milhões: `COPY` no importer é aceitável; o app Go continua em BLinq + `modelgen`.

Stand-in compartilhado: `examples/data/productmodel` + `productmodel/modelgen`.
Em app real: `nitrogen make internal/model/product.go --data` → `internal/modelgen/`.
Legado (mesmo pacote): `--same-package`.

### Tags do model (migration + runtime)

```go
//nitro:table=products
type Product struct {
    nitro.Model // UUID + DateTime UTC + soft delete

    Name   string  `json:"name" db:"name" validate:"required,min=2"`
    Price  float64 `json:"price" db:"price" validate:"gte=0"`
    Active bool    `json:"active" db:"active" default:"true" blinq:"index"`
}

// Hard delete: nitro.HardModel + //nitro:nosoftdelete
```

| Tag / diretiva | Efeito |
|----------------|--------|
| `db:"col"` | coluna |
| `validate:"…"` | validação Parse/Resource |
| `default:"…"` | default JSON se chave ausente |
| `transform:"…"` | sanitize/case **antes** do validate (`trim`, `titlecase=pt`, `digits`, `upper`, …) |
| `nitro.StringSlice` / `JSONSlice[T]` / `JSON[T]` | JSON por dialeto (PG JSONB / MySQL JSON / SQLite TEXT); Valuer/Scanner |
| `nitro.UUID` / `Date` / `TimeOfDay` / `DateTime` | tipos portáteis (não `string`/`time.Time` no model) |
| `nitro.Money` / `Measure` / `Decimal` | money (2 cols), unidades SI, decimal |
| `nitro.Latitude` / `Longitude` / `LatLng` | WGS84 float64 + 9 casas; SQL NUMERIC/DECIMAL(12,9) ou SQLite TEXT — [geo](../guide/geo.md) |
| `db:"col,jsonb"` / `blinq:"jsonb,gin"` | força JSON (+ índice GIN se `gin` no PG) |
| `blinq:"index"` | CREATE INDEX **e** Filterable+Sortable no Resource (se listas nil) |
| `blinq:"unique"` / `unique:"true"` | unique |
| `blinq:"pk"` / `primary:"true"` | PK (`id` já é) |
| `blinq:"soft"` / `DeletedAt` / `nitro.Model` | soft delete |
| `HardModel` / `//nitro:nosoftdelete` | DELETE físico |
| `blinq:"tenant"` | tenant |

Sem `notimestamps`/`nosoftdelete`, o gerador de migration **injeta** `id` (UUID), `created_at`, `updated_at`, `deleted_at`.
No runtime, embuta `nitro.Model` para o struct Go ter os mesmos campos.

### CLI migrations

```bash
nitrogen migrate:make models.go --name create_products
# → migrations/YYYYMMDDHHMMSS_create_products.sql
# app: db.MigrateUp(ctx)
```

---

## 7. Validação

```go
in, err := nitro.Parse[Product](c)
if err != nil {
    return err // 400 JSON | 422 fields
}
```

- Defaults: `default:"true"` ou `validate:"default=true"` — só se a chave JSON **não** veio no body.
- Transforms: `transform:"trim,titlecase=pt,digits,upper,emptyslice"` — pipeline **default → transform → validate**. Helpers: `nitro.Digits` / `IsDigits` / `SplitName` / `RandomDigits` / `IsEmail` / `NormalizeEmail`. Ver `examples/basics/transform`. **Não** escrever `toTitleCase` / `isDigits` / `randomDigits` no app.
- Config: `nitro.ConfigOf[T]()` / `MustConfig` / `LoadDotEnv` — nested + CSV `[]string` + aliases `env:"DB_DSN,DATABASE_URL"` + `Duration`/`url.URL` + `env:"X,overwrite"`. Guide `docs/guide/config.md`. **Não** reparsear `.env` nem mapear `flatEnv` na mão.
- Auth: `RequireRoles([]string{"admin"}, WithBypassRoles("super_admin"))`. Resource: `BeforeCreate`/`OnMutate`, `ExtraRoutes`, `Aliases`, `Only`/`Except`/`Replace`, PATCH merge on.
- BR validators: `nitro.RegisterBRValidators(v)` (opt-in). DB: `OpenFrom` + `Ready` (ou `OpenWithPool` + `EnsureSchema`). Health: `Ping` / `NamedHealth`. Body solto: `c.BindMap()`. Soft≠status: `FilterActive` / `SoftDeleteSQL`.
- Handlers padrão: `Me` / `AppInfo`; CSV: `c.CSV` / `c.CSVFrom` + `JSONCell`.
- Scaffold: `nitrogen new app [--basic|--microservice]`; `nitrogen install postgresql`; DTO: `nitrogen make:dto` (`nitro:"public"`). Exemplo: `examples/resource/dx` / `cleanarch`.
- Custom: `nitro.RegisterBRValidators(v)` para documentos BR; `v.Register("sku", …)` só para regras da **app**. Ver `examples/basics/validation`.
- Resource valida Create/Update automaticamente.

---

## 8. Auth

```go
auth := nitro.NewAuth(nitro.AuthConfig{
    JWTSecret:       os.Getenv("JWT_SECRET"),
    AccessTokenTTL:  15 * time.Minute,
    RefreshTokenTTL: 7 * 24 * time.Hour,
}).WithMemoryStore()

app := nitro.New()
app.AuthRoutes("/auth", auth)

api := app.Group("/api", nitro.JWTMiddleware(auth.Provider()))
api.Get("/profile", func(c *nitro.Ctx) error {
    return c.OK(nitro.Map{"user_id": c.UserID()})
})
api.Resource("/items", &Item{}, repo, &nitro.ResourceConfig{
    WriteMiddleware: []nitro.Handler{nitro.RequireRole("admin")},
})

admin := app.Group("/admin",
    nitro.JWTMiddleware(auth.Provider()),
    nitro.RequireRole("admin"),
)
admin.Resource("/items", &Item{}, repo) // JWT+admin em todas as rotas do Resource
```

**Não** inventar middleware global por path-prefix (`apiAuthGate`) — use `Group` + `WriteMiddleware` / `ReadMiddleware`.

---

## 9. Middleware e defaults

`nitro.New()` já liga: Recover, Logger, MaxBody, RequestID, security headers; CORS amplo em `EnvDevelopment`.

Opt-in comuns: `CORS`, `RateLimit`, `Compress`, `JWTMiddleware`, grupos `app.Group(prefix, mws...)`.

Listen: `nitro.Ok(app.Listen(":8080"))` ou `log.Fatal(app.Listen(...))` — graceful shutdown por default.

---

### v2 conventions — NÃO configure (STOP)

Nitro é Convenção sobre Configuração; os padrões abaixo são testados em `pkg/coc_contract_test.go`. Escrever o override à mão é defeito de review.

| Topic | Convention (zero config) | Nunca escreva |
|-------|--------------------------|-------------|
| Env | `nitro.New()` reads `NITRO_ENV` (`development`\|`dev`\|`local`, else production). Apps from the CLI pass `Env: nitro.ParseEnv(cfg.Env)` | `Config{Env: nitro.EnvDevelopment}` hard-coded |
| Resource path/wire | `app.Resource(&Product{}, repo)` → `/products`; JSON/DB names are snake_case of the Go field | `Resource("/products", …)` paths or `json`/`db` tags that only repeat the default |
| Multi-tenant | a model with a `tenant_id` column (`nitro.TenantModel`, or `make:scaffold … --tenant`) is auto-scoped; tenant comes from the JWT claim (`tenant_id`/`tenantId`/`tid`/`org_id`/`organization_id`) | `TenantScope: TenantFromCtx()` (only `NoTenantScope: true` to opt out); trusting `X-Tenant-ID` (ignored unless `TenantConfig.AllowHeader`) |
| Client IP | `c.ClientIP()` trusts forwarding headers only from private/loopback peers (nginx/ALB/Docker work as-is) | `SetTrustedProxies` unless peers are public (`Config.TrustedProxies`) |
| Middleware | `app.CORS().ETag().Compress().Timeout(d).RateLimit(n, w)`; per route `nitro.BasicAuth`, `nitro.APIKeyAuth`, `nitro.Skip`, `nitro.RedirectHTTPS` | `app.UsePost(CompressMiddleware())` placement by hand |
| Typed handlers | `nitro.Handle(func(ctx, *In) (*Out, error))`: path (`:id`→`ID`), query (`?unit_price`→`UnitPrice`) and body bind by JSON/snake_case field name | `param:`/`query:` tags that repeat the field name |
| Config errors | never panic: `app.Err()` / `Listen` return the first mistake | `recover()` around setup |
| IDs / request id | UUID v7 (`nitro.Model`); `X-Request-ID` is UUID v7 | custom id generators |
| Errors | `{"error": …}`; RFC 9457 via `Config{ErrorHandler: nitro.ProblemDetails()}` | hand-rolled error envelopes |

Removidos na 2.0.0 (não usar): `nitro.CORS/Compress/Timeout`, `nitro.OK/Created/NoContent` helpers, `MapAny`, `SerialID`, `WithCache`, `ResourceOpts` option structs — veja a tabela de migração em [`docs/guide/conventions.md`](../guide/conventions.md). App de referência gerado 100% pela CLI: [`examples/apps/cli-shop`](../../examples/apps/cli-shop/); tour sem configuração: [`examples/basics/conventions`](../../examples/basics/conventions/).

## 10. Template completo (colar e adaptar)

Estrutura alvo de uma API com um recurso `Note`:

```
app/
  models.go
  modelgen/
    models_gen.go           # nitrogen make models.go --data (DSL)
  migrations/
    YYYYMMDDHHMMSS_create_notes.sql
  main.go
  go.mod
```

### models.go

```go
package main

import nitro "github.com/rodrigocelsius/go-nitro/v3"

//nitro:table=notes
type Note struct {
    nitro.Model
    Title  string `json:"title" db:"title" validate:"required,min=1"`
    Body   string `json:"body" db:"body"`
    Active bool   `json:"active" db:"active" default:"true" blinq:"index"`
}
```

### main.go (esqueleto)

```go
package main

import (
    "context"
    "log"

    pgxadapter "github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v3"
    nitro "github.com/rodrigocelsius/go-nitro/v3"
)

func main() {
    ctx := context.Background()
    db, err := pgxadapter.Open(ctx, pgxadapter.DSN("postgres://postgres:postgres@localhost:5432/nitro?sslmode=disable"))
    if err != nil {
        log.Fatal(err)
    }
    defer db.Close()
    if err := db.MigrateUp(ctx); err != nil {
        log.Fatal(err)
    }

    store := pgxadapter.StoreOf[Note](db, "notes")

    app := nitro.New()
    app.Resource(&Note{}, store, &nitro.ResourceConfig{
        NoCache: true,
        // Filterable/Sortable inferidos de blinq:"index"; FilterRules para ops extras:
        FilterRules: []nitro.FilterRule{
            {Param: "q", Field: "title", Op: "icontains"},
        },
    })

    // Rota custom (opcional):
    // app.Get("/notes/search", func(c *nitro.Ctx) error { ... WhereIf ... })

    nitro.Ok(app.Listen(":8080"))
}
```

### Comandos

```bash
export DATABASE_URL='postgres://postgres:postgres@localhost:5432/nitro?sslmode=disable'
nitrogen make models.go --data
nitrogen migrate:make models.go --name create_notes
go run .
```

### Quando adicionar handler manual

- Agregações, desconto, workflows, payloads que não são o model.
- Padrão: `nitro.Parse[Input](c)` → service → `c.OK` / erros.
- Ver `ApplyDiscountHandler` em `examples/apps/cleanarch`.

---

## 11. Checklist de entrega

- [ ] Sistema/recurso novo gerado com CLI (`new` / `make:*` / `install`) quando aplicável
- [ ] Só APIs v1 (`c.OK`, `Parse`, sem `data/runtime`)
- [ ] CRUD via Resource **ou** CA (`usecase` + `handler`) — sem reinventar os 5 endpoints à toa
- [ ] DB via `pgxadapter.Open` (+ `MigrateUp` se houver schema)
- [ ] Metamodelo gerado ou stand-in coerente quando BLinq
- [ ] `nitro.Model` (UUID + soft) ou `HardModel` / serial explícito
- [ ] Tags `validate` / `transform` nos campos de escrita
- [ ] Sem `log` manual de listen/shutdown no `main`
- [ ] Auth só se o requisito pedir
- [ ] `go build` / `go test` / `nitrogen doctor` OK

---

## 12. Anti-padrões (rejeitar em review)

| Errado | Certo |
|--------|-------|
| ORM sem nome / “use um ORM” → GORM/sqlx/sqlc | **BLinq** (`StoreOf` + `modelgen`) — opt-out só se explícito |
| Cinco handlers CRUD / CA para CRUD simples | **`app.Resource`** + `routes.go` (`--resource`) |
| CRUD no `main` | `internal/handler/routes.go` `Register` |
| `return nitro.OK(x)` sucesso | `return c.OK(x)` |
| `c.BindJSON` / `QueryIntDefault` | `Parse` / `c.Int` |
| Pool pgx / `database/sql` direto | `pgxadapter.Open` |
| `data/runtime` / LINQ antigo | BLinq `query` + `field` |
| `product.Price.Gte` no struct row | `Products.Price.Gte` no metamodelo |
| 5 handlers CRUD manuais | `app.Resource` |
| `AutoID: true` + BIGSERIAL | `ID int64` (AutoID desliga sozinho) ou `AutoID: nitro.Ptr(false)` |
| SoftColumn sem Soft() | SoftColumn na Entity já liga soft; `Hard()` para opt-out |
| Duplicar campos id/timestamps | `nitro.Model` / `HardModel` |
| Schema só em `Exec` sem versionar (apps reais) | `migrate:make` + `MigrateUp` |
| CPF/CNPJ no `registerBuiltins` / `NewValidator()` | plugin `usecases/validator/br` + `RegisterBRValidators` |
| `toTitleCase` / `digitsOnly` / `isDigits` / `splitName` / `randomDigits` no app | `transform:"titlecase=pt,digits"` e `nitro.Digits` / `IsDigits` / `SplitName` / `RandomDigits` / `IsEmail` |
| Parser `.env` caseiro | `nitro.ConfigOf` / `LoadDotEnv` |
| CSV + `Fasthttp().SetBody` manual | `c.CSV` / `c.CSVFrom` / `JSONCell` / `c.Attachment` |
| Health ping + timeout manual | `nitro.Ping("name", pingFn)` |
| `/api/me` / root info manuais | `nitro.Me()` / `MeRoute` / `AppInfo` / `Info` |
| EnsureSchema + MigrateUp separados | `OpenFrom` + `db.Ready` |
| Resource sem DELETE (ou List custom) | `Only` / `Except` / `Replace` |
| CPF/CNPJ/phone/CEP na app (copiar algoritmo) | `nitro.RegisterBRValidators(v)` |
| `search_path` / CREATE SCHEMA na mão | `OpenFrom` / `OpenWithPool` + `EnsureSchema` |
| Wrap repo só p/ cache invalidate | `ResourceConfig.OnMutate` |
| DTO público manual | `nitrogen make:dto` / `nitro:"public"` |
| `type X []T` + Valuer/Scanner JSONB caseiro | `nitro.JSONSlice[T]` / `StringSlice` |
| Middleware global path-prefix (`apiAuthGate`) | `Group` + `ResourceConfig.WriteMiddleware` |

---

## 13. Mapa rápido de arquivos

| Precisa de… | Abra… |
|-------------|--------|
| Hello DB | `examples/data/blinq-hello/` |
| Resource + filtros | `examples/data/blinq/` |
| WhereIf handlers | `examples/data/blinq-handlers/` |
| Clean arch | `examples/apps/cleanarch/` (memória) · `examples/apps/cleanarch-blinq/` (BLinq) |
| Auth | `examples/auth/jwt/` |
| Validation custom | `examples/basics/validation/` |
| Transforms | `examples/basics/transform/` |
| Sintaxe Ctx | `docs/guide/context.md` · `docs/guide/request.md` |
| BLinq guide | `docs/guide/blinq.md` |
| Data layer | `docs/guide/data-layer.md` |
| Open/Store/Migrate | `data/adapter/pgx/open_gateway.go`, `migrate_adapt.go` |
| CLI | `cmd/nitrogen/main.go` |

---

## 14. Estilo de código gerado pela IA

- Português só em comentários de exemplo/README se o repo estiver em PT; identificadores em inglês.
- Comentário de cabeçalho no `main` com `export DATABASE_URL`, `go run .` e curls.
- Diff mínimo: não refatore o framework ao implementar uma app.
- Preferir composição igual aos exemplos v1 em vez de abstrações novas.
- Um recurso por migration inicial; migrations seguintes para alterações.

---

**Fim do playbook.** Se houver conflito entre docs antigas (v1) e este arquivo, **este arquivo vence**.
