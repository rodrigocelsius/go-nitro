# Autorização (`identity/authz`)

**Idioma:** [Português](authorization.md) · [English](../../guide/authorization.md)

Declare permissões e papéis uma vez; verifique-os em rotas, em Resources e em registros individuais.
O pacote fica no módulo `identity` (`github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz`), mas não depende dele:
lê o chamador de `c.Claims()`, então funciona atrás do `identity`, do `nitro.JWTMiddleware` ou de qualquer
middleware que preencha os mesmos valores da requisição.

## Permissões e papéis

```go
var Perms = authz.Define(
    authz.Resource("products", "read", "create", "update", "delete", "publish"),
    authz.Resource("orders", "read", "refund"),
    authz.Resource("users", "manage"),
)

var Roles = authz.Roles{
    "admin":   {"*"},                                  // tudo
    "manager": {"products.*", "orders.read", "users.manage"},
    "seller":  {"products.read", "products.create", "orders.read"},
}

az, err := authz.New(Perms, Roles,
    authz.BypassRoles("super_admin"), // passa em toda verificação, políticas incluídas
    authz.MFARoles("admin"),          // só vale numa sessão com segundo fator
)
```

- Uma permissão é `recurso.ação`. Um papel pode conceder `recurso.*` (todas as ações do recurso) ou `*`.
- `authz.New` falha no boot quando um papel concede uma permissão não declarada, um nome é malformado ou um papel
  de `MFARoles` não existe. Um erro de digitação nunca vira um 403 silencioso em produção.
- As verificações pedem a própria permissão: `Can("products.*")` exige uma concessão `products.*` ou `*`, não todas
  as ações de `products` uma a uma.
- Os papéis são resolvidos uma vez por combinação e ficam em cache. `az.SetRoles(roles)` troca as definições em
  tempo de execução (papéis editados por clientes e carregados do seu banco), validadas como no `New`.

## Rotas

```go
app.Use(az.Middleware()) // ou identity.WithAuthorizer(az), ou authz.SetDefault(az)

api := app.Group("/api", id.Middleware())
api.Post("/reports/export", h.Export, authz.Can("reports.export"))
api.Get("/billing", h.Billing, authz.CanAny("billing.read", "admin.*"))
api.Post("/payouts", h.Payout, authz.CanAll("payouts.create", "payouts.approve"), authz.RequireMFA())
```

| Situação | Status | `code` |
|----------|--------|--------|
| Sem claims na requisição | 401 | `UNAUTHENTICATED` |
| Permissão ausente | 403 | `FORBIDDEN` |
| `RequireMFA` sem segundo fator | 403 | `MFA_REQUIRED` |
| Permissão não declarada, ou nenhum Authorizer na requisição | 500 | — (falha fechado) |

Num handler, `authz.From(c)` devolve o `*authz.Subject`: `ID`, `Email`, `TenantID`, `Roles`, `AMR` e
`Can`, `CanAny`, `CanAll`, `HasRole`, `Bypass`, `MFA`, `Permissions()` (permissões efetivas, expandidas).

## Resources

`ResourceGuard` mapeia cada rota do Resource para uma permissão, pelo slot `Middleware` que o `ResourceConfig`
já tem:

```go
app.Resource(&Product{}, repo, nitro.ResourceConfig{
    Middleware: []nitro.Handler{id.Middleware(), authz.ResourceGuard("products")},
    Commands:   nitro.Commands(nitro.Cmd("publish", svc.Publish)),
})
```

| Rota | Permissão |
|------|-----------|
| `GET`/`HEAD` (lista, item, `/queries/…`) | `products.read` |
| `POST /products` | `products.create` |
| `PUT`/`PATCH /products/:id` | `products.update` |
| `DELETE /products/:id` | `products.delete` |
| `POST /products/:id/publish` (command de item) | `products.publish` |
| `POST /products/archive` (command de coleção) | `products.archive` |

Declare cada command como ação do recurso. Uma command de item não declarada responde 500; uma command de coleção
não declarada é verificada como `create`.

## Políticas por registro

Uma política decide uma permissão para um tipo de registro, combinando papéis com dono ou estado:

```go
authz.Policy(az, []string{"products.update", "products.delete"},
    func(ctx context.Context, s *authz.Subject, p *Product) bool {
        return s.Can("products.update") && (p.OwnerID == s.ID || s.HasRole("manager"))
    })

// num handler
if err := authz.Authorize(c, "products.update", product); err != nil {
    return err // 403
}

// nos hooks e commands do Resource (a requisição está no ctx)
nitro.ResourceConfig{
    BeforeUpdate: func(ctx context.Context, e any) error { return authz.AuthorizeContext(ctx, "products.update", e) },
    BeforeCreate: func(ctx context.Context, e any) error {
        s, err := authz.FromContext(ctx)
        if err != nil {
            return err
        }
        e.(*Product).OwnerID = s.ID
        return nil
    },
}
```

A decisão de `perm` sobre `obj` segue esta ordem: papéis de bypass passam; um `Engine` (abaixo) decide quando
configurado; uma política registrada para o tipo de `obj` e `perm` decide; senão, os papéis decidem. Uma política
que devolve `true` pode liberar um dono sem a permissão do papel: escreva a verificação de papel na política quando
quiser as duas. `Policy` entra em pânico com permissão não declarada ou curinga.

Para esconder registros de listagens em vez de recusá-los, continue usando `OwnerCheck` e `TenantScope` no
Resource (veja [resource-security.md](../../guide/resource-security.md)).

## Tenants

Com o `identity`, papéis são atribuídos por conta, globalmente ou num tenant:

```go
id.AssignRole(ctx, accountID, "manager", "acme")   // manager só no tenant acme
id.AssignRole(ctx, accountID, "seller", "")        // seller em todo lugar
```

- Uma sessão tem um tenant ativo. Seus papéis são os globais mais os daquele tenant; o access token os carrega
  com o tenant (`tid`) e a versão de autorização da conta (`azv`).
- `POST /auth/tenant {"tenant_id": "acme"}` troca o tenant ativo (`""` volta só aos papéis globais). A conta precisa
  pertencer ao tenant, senão a resposta é 403. Pertencer é ter o `TenantID` da própria conta ou qualquer papel no
  tenant; configure `Hooks.TenantMember` quando o app mantém as associações (organizações). Sessões de token
  recebem um novo access token na resposta; sessões de cookie guardam o tenant na sessão.
- Resources com `nitro.TenantModel` são filtrados pelo tenant do token, então um registro de outro tenant responde
  404.
- Mudar papéis incrementa o `azv`. Um token emitido antes da mudança usa os papéis novos na próxima requisição: na
  hora no processo que fez a mudança, em até `SessionCacheTTL` (15 s por padrão) nos outros.
- Papéis em `authz.MFARoles` (ou em `IDENTITY_MFA_REQUIRED_ROLES`) só valem em sessões autenticadas com segundo
  fator (`amr` com `otp`, `mfa`, `webauthn`, …): fora delas ficam fora do token, do `/auth/me` e das verificações. O
  usuário liga o TOTP em `POST /auth/mfa/totp` ([identity.md](identity.md#mfa-totp)).

`GET /auth/me` devolve o `tenant_id` ativo, os papéis e, com Authorizer, as `permissions` efetivas.

## Administração

```go
id.MountAdmin(app, "/admin", "users.manage")
```

| Rota | Ação |
|------|------|
| `GET /admin/accounts?email=…` | encontra uma conta |
| `GET /admin/accounts/:id` | conta, papéis (`?tenant_id=`) e tenants |
| `POST /admin/accounts/:id/roles` | `{"role", "tenant_id"}` |
| `DELETE /admin/accounts/:id/roles/:role` | `?tenant_id=` |
| `POST /admin/accounts/:id/disable`, `/enable` | só chamadores globais |

- O chamador precisa da permissão informada (`users.manage` aqui) no tenant ativo.
- Um chamador com tenant ativo administra só aquele tenant: contas fora dele respondem 404, outros tenants 403.
- Ninguém concede um papel que dá mais do que tem (`az.Covers`); papéis de bypass exigem um chamador bypass.
- Mudanças de papel, trocas de tenant e de status são eventos de auditoria (`role_assigned`, `role_unassigned`,
  `tenant_switched`, …) com o tenant.

## Engines externos

`authz.WithEngine(e)` entrega toda decisão (depois dos papéis de bypass) a uma implementação de

```go
type Engine interface {
    Can(ctx context.Context, s *authz.Subject, perm string, obj any) (bool, error)
}
```

para Casbin, OpenFGA, SpiceDB ou Cerbos. Os middlewares, o `ResourceGuard` e o `Authorize` continuam iguais.

### Casbin

O submódulo `identity/authz/casbinauthz` (`go get github.com/rodrigocelsius/go-nitro/modules/identity/authz/casbinauthz/v3`)
é esse motor sobre um `casbin.IEnforcer`:

```go
e, _ := casbinauthz.NewEnforcer(gormadapter) // casbinauthz.DefaultModel; adapter nil: em memória
e.AddPolicy("editor", "*", "posts", "*")              // (sub, dom, obj, act)
e.AddPolicy("auditor", tenantID, "reports", "export") // só em um tenant
e.AddGroupingPolicy("chief", "editor", tenantID)      // herança de papel por tenant
if err := casbinauthz.Validate(e, perms); err != nil { // obj.act exatos precisam estar declarados
    log.Fatal(err)
}
az := authz.MustNew(perms, roles, authz.WithEngine(casbinauthz.New(e)))
```

`posts.write` vira `(sub, tenant, "posts", "write")`, perguntado uma vez por papel do Subject e uma vez pelo id
dele, então as políticas podem citar os papéis que o identity atribui ou contas específicas. O `DefaultModel` é
RBAC com domínios (`*` no domínio ou na ação casa com qualquer um; o objeto usa `keyMatch`). Papéis de bypass nunca
chegam ao Casbin; sujeitos com permissões explícitas (API keys) ficam só com elas. Outros modelos:
`casbinauthz.WithRequest(func(name, s, res, act, obj) []any)` monta a requisição, por exemplo com o dono tirado de
`obj`. Use um enforcer sincronizado quando as políticas mudarem em execução.

## Sem o `identity`

```go
app.Use(az.Middleware())
api := app.Group("/api", nitro.JWTMiddleware(provider)) // preenche c.Claims(): sub, roles, tenant
api.Get("/products", h.List, authz.Can("products.read"))
```

Os papéis do Subject vêm do token. `RequireMFA` lê o valor `amr` da requisição (`c.Set("amr", []string{…})`)
quando o seu middleware o fornece.
