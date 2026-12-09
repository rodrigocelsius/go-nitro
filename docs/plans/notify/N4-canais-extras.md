# N4 — Canais extras

Cada submódulo tem seu commit dentro da fase e testa contra servidor HTTP falso.

- [x] `notify/twilio`: SMS (Messaging API), erros permanentes mapeados, número do destinatário em E.164.
- [ ] `notify/fcm`: push mobile (FCM HTTP v1, conta de serviço); tokens inválidos removem o dispositivo.
- [ ] `notify/webpush`: Web Push com VAPID (RFC 8030/8291/8292); assinatura removida em 404/410.
- [ ] `notify/whatsapp`: WhatsApp Cloud API com templates aprovados.
- [x] Dispositivos: `ntf_devices` (tokens selados), rotas `POST/DELETE /notifications/devices`.

## Conclusão

- Status: ⬜
- Commits: —
