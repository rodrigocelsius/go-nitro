# Notificações (`notify`)

**Idioma:** [English](../../guide/notify.md) · [Português](notify.md)

Notificações para usuários de apps go-nitro:
- um catálogo de tipos com templates por canal e idioma;
- `Send` dentro da transação do app (outbox);
- um despachante com novas tentativas que qualquer número de réplicas pode rodar;
- preferências do destinatário e descadastro com um clique;
- resumos (digest) e limites de envio;
- um feed no app com stream ao vivo (SSE);
- canais de e-mail, chat (Slack, Discord, Teams, Google Chat), SMS, WhatsApp e push (FCM, Web Push).

Exemplo: [`examples/modules/notify`](../../../examples/modules/notify/).

Use-o para mensagens **a pessoas** (seus usuários). Para avisar outros **sistemas**, use [webhooks](webhooks.md).
Um tipo também pode ir ao canal `webhook` para alcançar os dois.

## Instalação

```bash
nitrogen install postgresql   # opcional: notificações no banco (tabelas ntf_*), enviadas nas suas transações
nitrogen install identity     # opcional: monta a API do feed atrás da sessão; os e-mails do identity passam pelo notify
nitrogen install notify
nitrogen make:notification order.shipped --mail --inapp --category orders
```

O `install notify` acrescenta:
- `NOTIFY_SECRET` (aleatório, só no `.env`), `NOTIFY_DEVELOPMENT=true` e `NOTIFY_APP_URL`;
- um campo `Notify notify.Config` na config;
- `internal/notify/`: `types.go` com o catálogo, `templates/` e `setup.go`;
- a chamada em `cmd/server/main.go`.

Com o identity instalado, ele também:
- monta `/notifications`;
- declara `notifications.manage` em `internal/auth/roles.go`;
- configura `identity.WithMailer(notify.AuthMailer)`: os e-mails de cadastro, verificação e senha viram o tipo
  obrigatório `auth.message`.

`SMTP_URL` e `SMTP_FROM` são compartilhados com o identity. Sem eles, os e-mails vão para o log.

## Ligação

```go
//go:embed templates
var templates embed.FS

var Types = notify.Define(templates,
    notify.Type("invoice.paid", notify.Category("billing"), notify.Channels(notify.Mail, notify.InApp),
        notify.Sample(Invoice{Number: "A-1", Amount: 4200})),
    notify.Type("security.alert", notify.Channels(notify.Mail), notify.Required()),
    notify.Type("comment.created", notify.Channels(notify.Mail, notify.InApp), notify.Digest(15*time.Minute)),
)

sender, _ := cfg.Notify.MailSender()           // SMTP_URL, ou o log
n, err := notify.New(cfg.Notify,
    notify.WithTypes(Types),
    notify.WithMail(sender),
    notify.WithStore(sqlstore.New(db)),          // padrão: memória; sqlstore.Migrate(ctx, db) cria ntf_*
    notify.WithResolver(accounts),               // id → e-mail, telefone, nome, idioma, na hora da entrega
)
n.Mount(app, "/notifications", notify.Use(id.Middleware()), notify.RecipientOf(recipientOf))
go n.Start(ctx)                                  // despachante: workers + manutenção

// num caso de uso, na mesma transação da mudança de negócio
err = db.InTx(ctx, func(ctx context.Context) error {
    if err := invoices.MarkPaid(ctx, inv); err != nil {
        return err
    }
    _, err := n.Send(ctx, "invoice.paid", notify.To(inv.OwnerID), inv, notify.Key(inv.ID))
    return err
})
```

- **Outbox.** `Send` dentro do `db.InTx` grava a notificação e as entregas junto com a mudança de negócio. Os
  itens do feed que vencem agora são gravados na mesma transação e enviados aos streams abertos após o commit.
- **Destinatários.** `notify.To(ids...)` nomeia contas. O `Resolver` preenche e-mail, telefone, nome e idioma
  na entrega. Um `Recipient{Email: …}` sem id é um contato avulso: sem feed e sem preferências.
- **Opções de `Send`.**
  - `notify.Key(k)` torna o envio idempotente por tenant × destinatário × tipo.
  - `SendAt(t)` agenda a entrega.
  - `Tenant(id)` define o tenant.
  - `Locale("pt-BR")` escolhe o idioma.
  - `Via(notify.Mail)` restringe os canais.
- **Tipos.**
  - Os nomes são pontuados, em minúsculas.
  - A categoria (padrão: a primeira parte do nome) agrupa as preferências.
  - Tipos `Required()` ignoram os descadastros e não levam link de descadastro. Use-os só em mensagens de
    segurança e transacionais.
  - Tipos `Sensitive()` (links de login, verificação e redefinição; o `auth.message` gerado) guardam os dados
    selados com `NOTIFY_SECRET` e só os abrem para renderizar uma entrega. Não têm canal `InApp` nem digest.
  - `Digest(janela)` junta numa só, nos canais externos, as mensagens de um destinatário dentro da janela.

## Templates

Um diretório por tipo, um arquivo por parte de canal e um diretório por idioma sobrepondo qualquer um deles:

```
templates/invoice.paid/mail.subject.txt   Fatura {{.Data.Number}} paga
templates/invoice.paid/mail.txt           Olá {{.Recipient.Name}}, recebemos {{money .Data.Amount "BRL"}}.
templates/invoice.paid/mail.html          opcional; html/template, escapado
templates/invoice.paid/inapp.txt          primeira linha: título; o resto: corpo
templates/invoice.paid/url.txt            {{.Link "/invoices" .Data.Number}}
templates/invoice.paid/en/mail.subject.txt
```

Outras partes:
- `chat.txt` e `sms.txt`;
- `push.txt`: título e corpo;
- `whatsapp.txt`: um parâmetro do template por linha.

Os templates enxergam `.Data` (decodificado no tipo do exemplo), `.Recipient`, `.Items` (resumos), `.Locale`,
`.AppURL` e `.Link`. Também têm as funções `money` (em centavos), `date` e `url`.

Os idiomas caem de `pt-BR` para `pt` e depois para a raiz. `pt`, `es`, `de`, `fr` e outros usam vírgula decimal
e datas com o dia primeiro.

O `New` renderiza cada template contra o seu exemplo com `missingkey=error`: um erro de digitação falha no boot,
não às 3 da manhã.

## Canais

| Canal | Configuração | Notas |
| --- | --- | --- |
| `mail` | `notify.WithMail(cfg.MailSender())` ou `mail.SMTP{…}` | STARTTLS obrigatório fora do loopback; `List-Unsubscribe` + POST de um clique (RFC 8058) |
| `inapp` | embutido | feed, contagem de não lidas, stream |
| `chat` | embutido; destinos por tenant pela API | webhooks de entrada de Slack, Discord, Teams, Google Chat; uma vez por `Send` e tenant |
| `sms` | `notify/twilio` | números E.164 |
| `whatsapp` | `notify/whatsapp` | templates aprovados, mapeados por tipo |
| `push` | `notify.WithPush(fcm.New(…), webpush.New(…))` | dispositivos registrados pelo app ou navegador |
| `webhook` | `Hooks.OnWebhook` | ligue-o ao `wh.Publish` |
| `log` | embutido | desenvolvimento |

O `New` recusa um tipo cujo canal não esteja configurado.

Um erro de canal é repetido conforme `NOTIFY_SCHEDULE`: por padrão 30s, 2m, 10m, 1h e 6h, com jitter.
`notify.Permanent(err)` encerra as tentativas na hora.

Dispositivos de push que o serviço não conhece mais (`ErrDeviceGone`) são removidos.

## API HTTP

`Mount(app, prefixo, …)` registra estas rotas para o destinatário logado (`RecipientOf` devolve o tenant e o id):

| Rota | |
| --- | --- |
| `GET /` | feed, mais recentes primeiro: `?unread=true&limit=20&cursor=…` |
| `GET /unread-count` · `POST /read-all` · `POST /:id/read` · `DELETE /:id` | leitura e arquivamento |
| `GET /stream` | SSE: `unread_count`, `notification`, `ping`; até `NOTIFY_MAX_STREAMS` por destinatário; com `notify.StreamCheck(id.SessionCheck)` (gerado com o identity) termina com um evento `error` no heartbeat seguinte ao fim da sessão (logout, revogação, conta desativada) |
| `GET /preferences` · `PUT /preferences` | `{"preferences":[{"category":"billing","channel":"mail","enabled":false}]}` |
| `GET /devices` · `POST /devices` · `DELETE /devices/:id` · `GET /devices/config` | dispositivos de push; a config lista os tipos e a chave VAPID |
| `GET`/`POST /unsubscribe?token=…` | pública: o link assinado de cada e-mail |

Com `TenantOf` + `AuthorizeWith` (no identity, `notifications.manage`), entram também as rotas de administração
do tenant:
- `GET` e `POST /chat-targets`, `DELETE /chat-targets/:id`;
- `GET /deliveries?status=&channel=&type=&recipient_id=`;
- `POST /deliveries/:id/resend`.

Chame `n.CloseStreams()` antes de desligar o servidor. Sem isso, o desligamento espera os streams abertos. O
setup gerado faz isso no SIGINT/SIGTERM.

Com várias réplicas, use `notify.WithRelay(redisrelay.New(rdb))`. Ele repassa os eventos do feed, e assim um
stream numa réplica vê a notificação enviada por outra.

## Segurança

- `NOTIFY_SECRET` (≥ 32 bytes) sela em repouso as URLs de chat e os tokens de dispositivo (AES-GCM, com o id da
  linha como AAD). Também assina os tokens de descadastro. Mantenha-o estável e secreto.
- Destinos de chat e endpoints de Web Push são chamados pelo cliente anti-SSRF de `webhooks/safehttp`, que só
  aceita endereços públicos e os hosts conhecidos de cada serviço.
  - `NOTIFY_DEVELOPMENT=true` libera os locais. Nunca use em produção.
  - Os erros gravados nunca trazem URLs nem credenciais.
  - A API de administração mostra só o host.
- As rotas do feed tiram o destinatário só da sessão, e um id na URL é conferido contra ela (sem IDOR).
- A saída dos templates é escapada no `mail.html`. Os cabeçalhos são verificados contra CR/LF, e os assuntos
  ficam numa linha.
- Há um limite por destinatário e canal externo (`NOTIFY_RATE_LIMIT`, padrão 20 por hora). O excesso é pulado, e
  os resumos evitam chegar a ele. Cada envio toma uma das vagas do destinatário (`ntf_rate_slots`) de forma
  atômica, então nenhum número de workers e réplicas passa do limite; uma tentativa que falha devolve a vaga.
- Retenção: notificações, entregas e itens de feed mais velhos que `NOTIFY_RETENTION` (90 dias) são apagados.
- Tipos `Sensitive()` (o `auth.message` do identity) guardam os dados selados; com `StreamCheck(id.SessionCheck)`
  um stream do feed termina até um heartbeat depois da sessão.
- Cobertura: `TestSecurityEscaping`, `TestSecuritySensitiveData`, `TestSecurityMoneyRange`, `TestStreamCheck`,
  `FuzzTemplateData`, `FuzzUnsubscribeToken`, `mail: FuzzRenderHeaders`, `notifytest.StoreSuite/SendSlots`,
  `sqlstore: TestDispatchersOnPostgres` e as suítes do app `examples/apps/saas` (`TestXSS`, `TestCRLF`,
  `TestUnsubscribeTokens`, `TestLimits`, `TestResetTokenThroughNotify`, `TestDisabledAccountLosesFeedAndStream`).

## Testes

`notify/notifytest` traz um kit com relógio falso, um mailer que captura as mensagens e um gravador de eventos:

```go
k := notifytest.New(t, Types)
_, _ = k.Send(ctx, "invoice.paid", notify.To("u1"), inv)
k.Flush(t)                       // entrega o que vence no relógio do kit
mail := k.Mailer.Emails()[0]
k.Clock.Advance(time.Hour)       // resumos, novas tentativas
```

- `notifytest.StoreSuite(t, newStore)` verifica um `Store` próprio.
- `notifytest.NewSMTPServer` é um servidor SMTP local.
