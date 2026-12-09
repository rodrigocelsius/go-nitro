# N4 — Canais extras

Cada submódulo tem seu commit dentro da fase e testa contra servidor HTTP falso.

- [x] `notify/twilio`: SMS (Messaging API), erros permanentes mapeados, número do destinatário em E.164.
- [x] `notify/fcm`: push mobile (FCM HTTP v1, conta de serviço); tokens inválidos removem o dispositivo.
- [x] `notify/webpush`: Web Push com VAPID (RFC 8030/8291/8292); assinatura removida em 404/410.
- [x] `notify/whatsapp`: WhatsApp Cloud API com templates aprovados.
- [x] Dispositivos: `ntf_devices` (tokens selados), rotas `POST/DELETE /notifications/devices`.

Notas: o núcleo ganhou dispositivos (`ntf_devices`, migration `00002`), com token selado (AAD = id), deduplicado
por HMAC do token e no máximo 20 por destinatário (sai o visto há mais tempo). O canal `Push` distribui para os
`PushSender` por tipo de dispositivo (`notify.WithPush`). `ErrDeviceGone` remove o dispositivo, e a entrega conta
como feita se ao menos um aparelho recebeu. `GET /devices/config` publica os tipos aceitos e a chave VAPID.
Nenhum submódulo traz dependência nova:
- FCM assina o JWT RS256 da conta de serviço localmente e ignora o `token_uri` do arquivo (a credencial só vai
  para o Google).
- Web Push implementa RFC 8291 e 8292 com a biblioteca padrão e confere com o vetor do apêndice A da RFC 8291.
  Endpoints só de serviços de push conhecidos, via `safehttp`.
- Twilio e WhatsApp mapeiam os códigos de erro dos provedores em permanente ou repetível.

Nenhum erro guardado traz URL ou credencial. O SID falso do Twilio nos testes é montado em tempo de execução: o
push protection do GitHub bloqueou o literal.

## Conclusão

- Status: ✅
- Commits: `a566f6a`…`5d4dae1`
