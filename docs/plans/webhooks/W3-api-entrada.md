# W3 — API de gestão e entrada

- [ ] `Mount(app, prefix)`: rotas da seção 5.4 do plano, tenant do `authz.Subject` (ou `TenantOf` sem identity), permissões `webhooks.read`/`webhooks.manage`, limite de endpoints por tenant, URL validada por `safehttp.ValidateURL`.
- [ ] Segredo só na resposta de criação e de rotação (`Cache-Control: no-store`).
- [ ] Reenvio de mensagem (todos os endpoints ou um), recuperação desde uma data, evento `webhook.test`, reativação.
- [ ] Paginação por cursor nas listas; filtros por tipo e data.
- [ ] Entrada: `VerifyStandard(secret, Tolerance)`, `VerifyHMAC(header, prefix, secret)`, memória de `webhook-id` (store com TTL) → 409 em repetição; corpo cru limitado.
- [ ] Testes HTTP: matriz rota × papel × tenant (IDOR), segredo nunca em GET, entrada com assinatura inválida/antiga/repetida.

## Conclusão

- Status: ⬜
- Commit: —
