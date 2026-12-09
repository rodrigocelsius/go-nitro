# W3 — API de gestão e entrada

- [x] `Mount(app, prefix)`: rotas da seção 5.4 do plano, tenant do `authz.Subject` (ou `TenantOf` sem identity), permissões `webhooks.read`/`webhooks.manage`, limite de endpoints por tenant, URL validada por `safehttp.ValidateURL`.
- [x] Segredo só na resposta de criação e de rotação (`Cache-Control: no-store`).
- [x] Reenvio de mensagem (todos os endpoints ou um), recuperação desde uma data, evento `webhook.test`, reativação.
- [x] Paginação por cursor nas listas; filtros por tipo e data.
- [x] Entrada: `VerifyStandard(secret, Tolerance)`, `VerifyHMAC(header, prefix, secret)`, memória de `webhook-id` (store com TTL) → 409 em repetição; corpo cru limitado.
- [x] Testes HTTP: matriz rota × papel × tenant (IDOR), segredo nunca em GET, entrada com assinatura inválida/antiga/repetida.

Notas: além das rotas da seção 5.4, `POST /endpoints/:id/disable` (desativação manual, motivo `manual`). Sem
identity, `TenantOf` + `AuthorizeWith`; `Use(...)` põe o middleware de autenticação só nas rotas da API. O
`Resource` exportado (`authz.Resource("webhooks", "read", "manage")`) entra no `authz.Define` do app. O cursor é
opaco (base64 de `created_at|id`), página de 1 a 100 (padrão 50). `SendTest` envia `webhook.test` só ao endpoint
pedido, mesmo que ele filtre tipos; endpoint desativado → 409 `ENDPOINT_DISABLED`. Na entrada, o id só é
guardado depois da assinatura válida (pedido recusado não "queima" o id), com escopo por remetente (hash dos
segredos), por 2× a tolerância; `RememberIn(store)` compartilha a memória entre réplicas. `VerifyHMAC` aceita hex
ou base64 (GitHub, Shopify…) comparando as duas formas sempre. Achado no teste de matriz: `c.Header` do fasthttp
devolve string que aponta para o buffer da requisição; o tenant vindo de `TenantOf` é clonado antes de ir ao
store (senão o próximo request reescrevia o tenant gravado no store em memória). `govulncheck` aponta
GO-2026-6859 no `net/http` do Go 1.26.10 da máquina (corrigido no 1.26.11): toolchain, não código.

## Conclusão

- Status: ✅
- Commit: (este commit)
