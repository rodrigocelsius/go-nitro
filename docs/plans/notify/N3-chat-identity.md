# N3 — Chat e integrações

- [x] Canal `chat`: Slack, Discord, Microsoft Teams, Google Chat por URL de incoming webhook, via `webhooks/safehttp`; URL validada por domínio do serviço e selada.
- [x] Alvos de chat por tenant (`/notifications/chat-targets`, `notifications.manage`), filtrados por categoria; reenvio e listagem de entregas para o admin do tenant.
- [x] Canal `webhook` como gancho (`OnWebhook`) para o app publicar no módulo webhooks.
- [x] Ponte com o identity: `identity.Mailer` sobre o notify (tipos `auth.*` obrigatórios, idioma da conta) — gerada pela CLI; teste ponta a ponta (cadastro → e-mail de verificação entregue pelo notify).

Notas: chat é canal do tenant, não do destinatário. Sai uma postagem por `Send` e tenant (não uma por destinatário),
fica fora das preferências e vai para os alvos cuja lista de categorias inclui a do tipo (lista vazia = todas). URLs
são validadas por serviço (host e caminho do incoming webhook, https sem porta), passam pelo `safehttp` (inclusive
na conexão), ficam seladas (AES-GCM, HKDF do `NOTIFY_SECRET`, id como AAD) e a API mostra só o host. O erro
guardado na entrega nunca traz a URL: o `*url.Error` do cliente é desembrulhado. 404/410 e outros 4xx são
permanentes; 408/429/5xx repetem, e com vários alvos um erro transitório repete a entrega toda (pode duplicar nos que
já receberam). Admin do tenant: `TenantOf` + `AuthorizeWith` (`notifications.manage`). Sem os dois, as rotas não
são montadas. O canal `webhook` já existia desde a N1 (gancho `OnWebhook`); aqui ganhou teste.

A ponte com o identity é código gerado pela CLI (o `notify` não importa o identity, P2). O gerador e o teste
ponta a ponta (cadastro → e-mail de verificação entregue pelo notify) ficam na N5, com o `nitrogen install notify`.

## Conclusão

- Status: ✅
- Commit: (este commit)
