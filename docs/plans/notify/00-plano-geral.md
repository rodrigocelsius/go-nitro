# Plano: módulo `notify` — notificações multicanal

> Módulo opcional `github.com/rodrigocelsius/go-nitro/notify/v2`: o app declara tipos de notificação
> (`invoice.paid`, `comment.mentioned`) com templates por canal e idioma, e o módulo entrega para cada destinatário
> por e-mail, in-app (feed com contador e tempo real), chat (Slack/Discord/Teams), SMS e push, respeitando
> preferências, com retry, idempotência, atraso e resumo (digest).

## Sumário

1. [O que já existe](#1-o-que-já-existe)
2. [Referências e concorrentes](#2-referências-e-concorrentes)
3. [Escopo](#3-escopo)
4. [Arquitetura](#4-arquitetura)
5. [Especificação](#5-especificação)
6. [Segurança](#6-segurança)
7. [DX](#7-dx)
8. [Fases](#8-fases)
9. [Testes](#9-testes)
10. [Riscos](#10-riscos)
11. [Fontes](#fontes)

## 1. O que já existe

**No go-nitro:** o `identity` tem mailer SMTP (STARTTLS, TLS implícito, `net/mail`, servidor ESMTP falso nos
testes), `LogMailer`, templates en/pt-BR e limite por endereço; `nitro.SSECreate` (server-sent events);
`scheduler/`; `queue/`. Nada de feed in-app, preferências ou canais além de e-mail.

**Em `../Prod`:**

- `notification_saas` — plano e serviços de um SaaS estilo Knock/Novu (gestão em Go Nitro, workflows/entrega em
  Rust): apps/tenants, workflows, templates versionados com locales, canais BYOP (SMTP, Twilio, FCM, Slack),
  preferências usuário × categoria × canal, feed in-app, messages/attempts com retry/DLQ, idempotency key. As
  críticas ao Keyzen (OTP síncrono por plugin, canais em stub, sem tracking de entrega, sem preferências) são a
  lista do que este módulo precisa resolver dentro do app, sem serviço separado.
- `webhook/webhook_saas` — mesmo padrão de entrega; aqui reaproveitado via `webhooks/safehttp` e o mesmo desenho
  de lease.

## 2. Referências e concorrentes

| Referência | O que tem | O que levar |
|------------|-----------|-------------|
| Laravel Notifications | Classe de notificação com `via()` e `toMail/toDatabase/toBroadcast/toSlack`; canal `database` + `broadcast`; filas | Tipo de notificação com canais e conteúdo por canal; feed = canal de banco |
| Rails Noticed (3.x) | Notifiers, delivery methods (database, ActionCable, e-mail, SMS, Slack), registros de notificação | Separar o evento (1 registro) das entregas (N por canal) |
| Goravel (Go, estilo Laravel) | Fachada opcional de notificações com canais mail/database/custom e `make:notification` | Gerador na CLI (`nitrogen make:notification`) |
| Knock / Novu / Courier | Workflows, preferências, inbox in-app com SDK, digest, multi-tenant | Preferências por categoria × canal, digest, inbox com contador e tempo real |
| nikoksr/notify, go-pkgz/notify (Go) | Envio para muitos serviços (Slack, Telegram, e-mail, webhook), sem persistência | Interface `Channel` simples para adaptadores de terceiros |
| RFC 8058 | `List-Unsubscribe` + `List-Unsubscribe-Post` (um clique) | Descadastro por link assinado e cabeçalhos |

Nenhuma biblioteca Go encontrada junta persistência, preferências, feed in-app e entrega durável; as que existem
são "enviar para N serviços". O valor deste módulo é a parte de produto (feed, preferências, retry, idempotência)
integrada ao app.

## 3. Escopo

**Dentro:** catálogo de tipos com categoria e canais; templates por canal/idioma (`text/template` para texto,
`html/template` para HTML), validados no boot; destinatários (conta do identity ou contato avulso); envio
assíncrono durável com retry, idempotência, atraso (`SendAt`) e digest; canais `mail`, `inapp`, `chat`
(Slack/Discord/Teams/Google Chat por URL de incoming webhook), `webhook` (ponte para o módulo webhooks por gancho);
preferências e descadastro; feed in-app com API, contador de não lidas e SSE; registro de entregas.

**Submódulos (N4):** `notify/twilio` (SMS), `notify/fcm` (push mobile), `notify/webpush` (Web Push VAPID),
`notify/whatsapp` (WhatsApp Cloud API).

**Fora:** editor visual de templates, templates editados por tenant em produção (só código; evita injeção de
template), jornadas de marketing (Customer.io/Braze), analytics de abertura/clique.

## 4. Arquitetura

```
notify/                        github.com/rodrigocelsius/go-nitro/notify/v2
  notify.go                    New, Config, Define (catálogo), Send
  template.go                  templates por canal/idioma, validação no boot
  dispatcher.go                workers, lease, retry, digest, atraso
  channel.go                   interface Channel; mail, inapp, chat, log
  mail/                        Sender SMTP (porta do identity, endurecido) + LogSender
  feed.go, http.go             API do feed, preferências, descadastro, SSE
  memstore.go, store.go
  notifytest/                  canais falsos, relógio, StoreSuite
notify/sqlstore/               submódulo: BLinq + migrations (prefixo ntf_)
notify/{twilio,fcm,webpush,whatsapp}/   submódulos de canal (N4)
```

Fluxo: `n.Send(ctx, "invoice.paid", to, data, notify.Key(k))` grava, na transação do app, a notificação e uma
entrega por destinatário × canal permitido pelas preferências. Workers reservam entregas vencidas (lease), renderizam
o template no idioma do destinatário, entregam e gravam o resultado. O canal `inapp` entrega na hora (grava o item
do feed e publica no hub de tempo real).

### Tabelas (prefixo padrão `ntf_`)

| Tabela | Colunas principais |
|--------|-------------------|
| `ntf_notifications` | id, tenant_id, type, recipient_id, data (JSON), idempotency_key, digest_key, send_at, created_at |
| `ntf_deliveries` | id, notification_id, channel, status (`pending`/`sent`/`failed`/`skipped`), attempts, next_at, lease_until, error, sent_at |
| `ntf_feed` | id, tenant_id, recipient_id, type, title, body, url, data, read_at, archived_at, created_at |
| `ntf_preferences` | recipient_id, tenant_id, category, channel, enabled |
| `ntf_chat_targets` | id, tenant_id, kind (`slack`/`discord`/`teams`/`gchat`), url (selada), categories |
| `ntf_devices` (N4) | recipient_id, kind (`fcm`/`webpush`), token/subscription (selado), last_seen |

## 5. Especificação

### 5.1 Catálogo e templates

```go
//go:embed templates
var tpl embed.FS

var Types = notify.Define(tpl,
    notify.Type("invoice.paid", notify.Category("billing"), notify.Channels(notify.Mail, notify.InApp)),
    notify.Type("security.new_login", notify.Category("security"), notify.Required(), notify.Channels(notify.Mail)),
    notify.Type("comment.mentioned", notify.Category("social"), notify.Channels(notify.InApp, notify.Mail),
        notify.Digest(15*time.Minute)), // junta menções em um e-mail
)
// templates/invoice.paid/mail.subject.txt, mail.html, mail.txt, inapp.txt — e pt-BR/… por idioma
```

- `Define` falha no boot se faltar template de um canal declarado, se um template não compilar ou se usar
  campo inexistente nos dados de exemplo (`notify.Sample(T{})`).
- Categoria `Required` (segurança, transacional) ignora preferências de descadastro do canal e-mail.

### 5.2 Envio

- `Send(ctx, type, to []Recipient | ids, data, opts…)`: `Key` (idempotência por destinatário × tipo), `SendAt`,
  `Tenant`, `Locale`, `Channels` (subconjunto).
- Destinatário: `Recipient{ID, Email, Phone, Locale, Name, TenantID}`; com só o ID, `Resolver` busca (o `nitrogen
  install` liga ao identity).
- Retry: imediato, 30 s, 2 min, 10 min, 1 h, 6 h (jitter); erro permanente do canal (endereço inválido, 4xx do
  provedor) não tenta de novo.
- Digest: entregas com o mesmo `digest_key` (tipo + destinatário) dentro da janela viram uma só, com a lista de
  itens no template.
- Limite por destinatário por janela (padrão 20/h por canal externo), excedente vira digest ou `skipped`.

### 5.3 Feed in-app e API (montada em `/notifications`, usuário logado)

| Rota | Ação |
|------|------|
| `GET /` (`?unread=true&cursor=`) | itens do feed do usuário |
| `GET /unread-count` | contador |
| `POST /:id/read` · `POST /read-all` · `DELETE /:id` | marcar lida, todas, arquivar |
| `GET /stream` | SSE: `notification` e `unread_count` em tempo real (hub em processo; Redis pub/sub opcional para réplicas) |
| `GET` · `PUT /preferences` | categorias × canais do usuário (categorias `Required` aparecem travadas) |
| `GET` · `POST /unsubscribe?token=` | público, token assinado (HMAC) por destinatário × categoria; `POST` atende o um-clique da RFC 8058 |

Administração (tenant, `notifications.manage`): alvos de chat do tenant (`/notifications/chat-targets`), listagem
de entregas e reenvio.

### 5.4 Canais

- `Mail`: `mail.Sender` (SMTP portado do identity, com `List-Unsubscribe`/`List-Unsubscribe-Post`,
  `Message-ID`, multipart texto+HTML); `LogSender` em desenvolvimento.
- `InApp`: grava no feed e publica no hub.
- `Chat`: POST JSON no formato de cada serviço, via `webhooks/safehttp`.
- `Webhook`: não entrega; chama o gancho `OnWebhook` (o app liga ao `webhooks.Publish`).
- `Channel` é uma interface (`Name()`, `Deliver(ctx, Delivery) error`, `Permanent(err) bool`) para canais próprios.

### 5.5 Integração com o identity

O `nitrogen install notify` gera um `identity.Mailer` que envia os e-mails do identity (verificação, reset,
alertas de MFA) pelo `notify` (tipos `auth.*` com categoria `Required`), ganhando registro de entrega e retry. O
`identity` continua sem depender do `notify`.

## 6. Segurança

| Ameaça | Defesa |
|--------|--------|
| XSS no feed/e-mail com dados do usuário | `html/template` para HTML (escape contextual), texto puro no feed; teste com payloads XSS |
| Injeção de cabeçalho de e-mail (CRLF em assunto/nome) | Assunto e endereços validados (`net/mail`), CR/LF recusados; teste dedicado |
| Injeção de template | Templates só do código (embed), nunca do usuário; dados só como valores |
| IDOR no feed e preferências | Toda consulta filtra por destinatário e tenant do token; matriz de testes |
| Descadastro forjado / de outra pessoa | Token HMAC com destinatário + categoria + versão; não revela e-mail |
| SSRF nos alvos de chat e Web Push | `safehttp`; URL de chat validada por domínio do serviço (hooks.slack.com, discord.com, …) |
| Spam/abuso (envio em massa, bombardeio de e-mail) | Limite por destinatário, idempotência, digest |
| Vazamento de tokens de dispositivo e URLs de chat | Selados em repouso; nunca devolvidos inteiros pela API |
| SSE como vetor de DoS | Limite de conexões por usuário, heartbeat, timeout |

## 7. DX

```bash
nitrogen install notify               # store SQL se houver banco, templates de exemplo, Mount + Start, ponte com identity
nitrogen make:notification invoice.paid --mail --inapp
```

```go
n, _ := notify.New(cfg.Notify, notify.WithStore(sqlstore.New(db)), notify.WithTypes(Types),
    notify.WithMail(mail.SMTP(cfg.Notify.SMTPURL)), notify.WithResolver(identityResolver))
n.Mount(app, "/notifications")
go n.Start(ctx)

n.Send(ctx, "invoice.paid", notify.To(accountID), InvoicePaid{Number: inv.Number, Total: inv.Total},
    notify.Key(inv.ID))
```

## 8. Fases

| Fase | Entregas |
|------|----------|
| [N0](N0-preparacao.md) | Módulo, ADR, contratos |
| [N1](N1-nucleo.md) | Catálogo + templates, Send, dispatcher, canais mail/inapp/log, store em memória |
| [N2](N2-persistencia-feed.md) | `sqlstore`, feed API + SSE, preferências, descadastro, digest, atraso, limites, OTEL |
| [N3](N3-chat-identity.md) | Canal chat, ponte webhook, ponte com o identity, admin do tenant |
| [N4](N4-canais-extras.md) | Submódulos Twilio, FCM, Web Push, WhatsApp; dispositivos |
| [N5](N5-cli-docs-seguranca.md) | CLI (`install notify`, `make:notification`), exemplo, guias, testes de segurança do módulo |

## 9. Testes

- Canais falsos (`notifytest`) com falhas programáveis; servidor SMTP falso (do identity).
- Templates: falta de template, campo inexistente, idioma com fallback, escape de HTML.
- Concorrência: vários dispatchers, cada entrega uma vez.
- Feed: paginação, contador, SSE recebendo item novo, isolamento entre usuários e tenants.
- Preferências e categorias obrigatórias; descadastro um-clique.
- Digest com relógio falso.

## 10. Riscos

| Risco | Mitigação |
|-------|-----------|
| Provedores externos mudam API (FCM, WhatsApp) | Submódulos separados, testes com servidor falso + contrato documentado |
| Hub SSE em várias réplicas | Redis pub/sub opcional; sem ele, o cliente recebe no próximo poll do contador |
| Volume de feed | Retenção configurável e índices por destinatário |

## Fontes

- Laravel Notifications: <https://laravel.com/docs/notifications>
- Noticed (Rails): <https://github.com/excid3/noticed>
- Goravel Notifications: <https://pre.goravel.dev/digging-deeper/notifications.html>
- Novu (Go quickstart): <https://docs.novu.co/quickstarts/go>; Courier Go: <https://www.courier.com/docs/quickstarts/go.md>
- nikoksr/notify: <https://github.com/nikoksr/notify>; go-pkgz/notify: <https://github.com/go-pkgz/notify>
- RFC 8058 (one-click unsubscribe)
- `../Prod/notification_saas/notification_saas.md`, `../Prod/notification_saas/melhoria_notif.md`
