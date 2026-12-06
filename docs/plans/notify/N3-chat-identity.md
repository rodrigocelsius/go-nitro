# N3 — Chat e integrações

- [ ] Canal `chat`: Slack, Discord, Microsoft Teams, Google Chat por URL de incoming webhook, via `webhooks/safehttp`; URL validada por domínio do serviço e selada.
- [ ] Alvos de chat por tenant (`/notifications/chat-targets`, `notifications.manage`), filtrados por categoria; reenvio e listagem de entregas para o admin do tenant.
- [ ] Canal `webhook` como gancho (`OnWebhook`) para o app publicar no módulo webhooks.
- [ ] Ponte com o identity: `identity.Mailer` sobre o notify (tipos `auth.*` obrigatórios, idioma da conta) — gerada pela CLI; teste ponta a ponta (cadastro → e-mail de verificação entregue pelo notify).

## Conclusão

- Status: ⬜
- Commit: —
