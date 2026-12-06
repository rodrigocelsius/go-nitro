# F3 — Autorização

Objetivo: o app declara permissões, papéis e políticas uma vez; o módulo aplica em rotas e Resources.

## Entregas

- [ ] Pacote `identity/authz` independente do `identity` (funciona com qualquer `JWTMiddleware` que preencha `c.Claims()`).
- [ ] `authz.Define(authz.Resource("products", "read", ...))` e `authz.Roles{...}` com curingas `recurso.*` e `*`; validação no boot (papel com permissão desconhecida → erro).
- [ ] `authz.New(perms, roles, opts...)` → `*Authorizer` com cache de permissões por conjunto de papéis.
- [ ] `Subject` (id, e-mail, tenant, papéis, permissões efetivas) via `authz.From(c)`.
- [ ] Middlewares: `Can(perm)`, `CanAny(perms...)`, `CanAll(perms...)`, `ResourceGuard("products")` (GET→read, POST→create, PUT/PATCH→update, DELETE→delete, `POST /:id/<cmd>` → `products.<cmd>`), `RequireMFA()`.
- [ ] Políticas por registro: `authz.Policy[T](az, perms, func(ctx, Subject, *T) bool)` e `authz.Authorize(c, perm, obj)`.
- [ ] `BypassRoles("super_admin")`.
- [ ] Interface `Authorizer` (`Can(ctx, Subject, perm, obj)`) para motores externos.
- [ ] Integração com `identity`: atribuições de papel por conta (globais e por tenant) no store; claims com papéis do tenant ativo; `POST {prefix}/tenant` troca o tenant ativo; `azv` invalida caches; papéis marcados como "exigem MFA" só entram na sessão que passou MFA (ativado em F4).
- [ ] Métodos de administração no serviço (`AssignRole`, `UnassignRole`, `RolesOf`) e rotas opcionais `MountAdmin` protegidas por permissão.
- [ ] Guia `docs/guide/authorization.md`.

## Testes

- [ ] Curingas, bypass, validação no boot, cache.
- [ ] `ResourceGuard` em Resource real (memória) por método e command.
- [ ] Políticas de dono; IDOR entre tenants; troca de tenant sem associação → 403.

## Conclusão

- Status: ⬜
- Commit: —
