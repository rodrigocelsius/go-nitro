# F3 — Autorização

Objetivo: o app declara permissões, papéis e políticas uma vez; o módulo aplica em rotas e Resources.

## Entregas

- [x] Pacote `identity/authz` independente do `identity` (funciona com qualquer `JWTMiddleware` que preencha `c.Claims()`).
- [x] `authz.Define(authz.Resource("products", "read", ...))` e `authz.Roles{...}` com curingas `recurso.*` e `*`; validação no boot (papel com permissão desconhecida → erro).
- [x] `authz.New(perms, roles, opts...)` → `*Authorizer` com cache de permissões por conjunto de papéis.
- [x] `Subject` (id, e-mail, tenant, papéis, permissões efetivas) via `authz.From(c)`.
- [x] Middlewares: `Can(perm)`, `CanAny(perms...)`, `CanAll(perms...)`, `ResourceGuard("products")` (GET→read, POST→create, PUT/PATCH→update, DELETE→delete, `POST /:id/<cmd>` → `products.<cmd>`), `RequireMFA()`.
- [x] Políticas por registro: `authz.Policy[T](az, perms, func(ctx, Subject, *T) bool)` e `authz.Authorize(c, perm, obj)`.
- [x] `BypassRoles("super_admin")`.
- [x] Interface `Authorizer` (`Can(ctx, Subject, perm, obj)`) para motores externos.
- [x] Integração com `identity`: atribuições de papel por conta (globais e por tenant) no store; claims com papéis do tenant ativo; `POST {prefix}/tenant` troca o tenant ativo; `azv` invalida caches; papéis marcados como "exigem MFA" só entram na sessão que passou MFA (ativado em F4).
- [x] Métodos de administração no serviço (`AssignRole`, `UnassignRole`, `RolesOf`) e rotas opcionais `MountAdmin` protegidas por permissão.
- [x] Guia `docs/guide/authorization.md`.

## Testes

- [x] Curingas, bypass, validação no boot, cache.
- [x] `ResourceGuard` em Resource real (memória) por método e command.
- [x] Políticas de dono; IDOR entre tenants; troca de tenant sem associação → 403.

## Notas de implementação

- A interface para motores externos chama-se `authz.Engine` (`Can(ctx, *Subject, perm, obj) (bool, error)`, via
  `authz.WithEngine`), porque `*authz.Authorizer` é o tipo concreto devolvido por `authz.New`.
- Ordem da decisão (`Authorizer.Allowed`): papéis de bypass → `Engine` (se houver) → política registrada para o tipo
  do objeto e a permissão → papéis. Permissão não declarada ou request sem Authorizer → 500 (falha fechada).
- `ResourceGuard` deduz o command pelo último segmento do caminho; command de coleção não declarado cai em `create`
  (documentado: declarar cada command como ação do recurso).
- Papéis editáveis em banco: `az.SetRoles(roles)` (validado como no `New`, limpa o cache); não há tabela `auth_roles`.
- Integração (`identity.WithAuthorizer`): o middleware anexa o Authorizer e `amr` ao request; papéis de
  `authz.MFARoles` só entram em sessões com segundo fator (passa a valer na F4); `AssignRole` recusa papel não
  definido. No bearer, um cache por conta (`SessionCacheTTL`) guarda status, `sessions_since` e `azv`: token com `azv`
  antigo usa os papéis atuais (na hora neste processo, em até 15 s nos outros) e conta desativada é recusada.
- `POST {prefix}/tenant` valida associação (`TenantID` da conta, papel no tenant ou `Hooks.TenantMember`).
  `Store.TenantsOf` e `Event.TenantID` (coluna `tenant_id` na auditoria) entraram no contrato e na `StoreSuite`.
- `MountAdmin(app, prefix, perm)`: chamador com tenant ativo administra só aquele tenant (contas de fora → 404,
  outro tenant → 403), não desativa contas e não entrega papel acima do próprio (`az.Covers`).
- Escopo de listagem por dono (plano §8.6) continua com `OwnerCheck`/`TenantScope`; sem mudança no core.

## Conclusão

- Status: ✅
- Commit: (este commit)
