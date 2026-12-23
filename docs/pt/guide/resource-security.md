# Segurança do Resource

**Idioma:** [Português](resource-security.md) · [English](../../guide/resource-security.md)

O `app.Resource` **não** acrescenta autenticação sozinho: sem configuração, expõe o CRUD completo.

## Padrão obrigatório

```go
auth := nitro.NewAuth(nitro.AuthConfig{JWTSecret: secret}).WithMemoryStore()
app.AuthRoutes("/auth", auth)
app.SetDefaultResourceMiddleware(nitro.JWTMiddleware(auth.Provider()))

app.Resource(&model.Album{}, stores.Albums) // protegido: herda o JWT

// Aberto de propósito (raro):
app.Resource(&model.Ping{}, store, &nitro.ResourceConfig{
    Public: true,
    Only:   []string{nitro.ActionList, nitro.ActionGet},
})
```

Com o módulo `identity`, `app.SetDefaultResourceMiddleware(id.Middleware())` faz o mesmo papel.

## Trava de produção

Em `EnvProduction`, um Resource sem `Middleware`/`Read`/`Write` e sem `Public: true` é erro de configuração: o app não
sobe. Em desenvolvimento, só um aviso. `Config.Security.AllowUnauthenticatedResources` troca a recusa por aviso; evite.

## Dono e tenant

1. Resolva o tenant em toda requisição, depois do JWT:

```go
app.Use(nitro.JWTMiddleware(auth.Provider()))
app.Use(nitro.TenantMiddleware(nitro.TenantConfig{Require: true}))
```

O header `X-Tenant-ID` é ignorado por padrão: um tenant enviado pelo cliente é um IDOR. Ligue `AllowHeader` só para
chamadas internas ou atrás de um gateway que sobrescreve o header.

2. O CRUD é isolado **sozinho** quando o model tem a coluna `tenant_id` (`nitro.TenantModel`, ou
   `nitrogen make:scaffold Order … --tenant`). Para linhas de um usuário, use `OwnerCheck` com `nitro.Owner` (leitura,
   atualização e exclusão; não a lista).

3. Defesa em profundidade: **row level security** do Postgres pelo tenant da requisição.

```go
db, err := sqladapter.OpenEnv(ctx, sqladapter.WithSetLocal(func(ctx context.Context) map[string]string {
    return map[string]string{"app.tenant_id": nitro.TenantFrom(ctx)}
}))
```

```sql
ALTER TABLE orders ENABLE ROW LEVEL SECURITY;
ALTER TABLE orders FORCE ROW LEVEL SECURITY;   -- vale também para o dono da tabela
CREATE POLICY tenant ON orders
  USING      (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid)
  WITH CHECK (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);
```

   Conecte com um papel que não seja superusuário nem `BYPASSRLS`, e mantenha o `NULLIF`: depois da transação, a
   configuração volta como `''`, não `NULL`. Sem tenant, a política nega tudo. Funciona com PgBouncer em modo transação.
   Dentro de uma transação aberta sem o tenant, use `db.InScope(nitro.WithTenant(ctx, id), fn)`.

Um `*ResourceConfig` pode servir a vários Resources: ele é copiado, nunca alterado.

## Faça / não faça

| Faça | Não faça |
|------|----------|
| `SetDefaultResourceMiddleware` uma vez | `Public: true` em tudo para calar avisos |
| coluna `tenant_id` + `TenantMiddleware`, ou `OwnerCheck` | confiar em filtros da lista contra IDOR |
| `readonly` / `computed` em privilégios e derivados ([models](models.md)) | aceitar `role` ou saldo vindos do cliente |
| `Roles` nos Commands sensíveis ([Commands](business-resource.md)) | rota avulsa fora do Resource |

Auditorias: [`AUDIT.md`](../security/AUDIT.md) · [revisão da versão 3](../security/2026-12-v3-review.md).
