# Notifications (`notify`)

**Language:** [English](notify.md) · [Português](../pt/guide/notify.md)

User notifications for go-nitro apps: a catalog of types with templates per channel and locale, `Send` inside
the app's transaction (outbox), a dispatcher with retries that any number of replicas can run, recipient
preferences and one-click unsubscribe, digests, rate limits, an in-app feed with a live stream (SSE), and
channels for e-mail, chat (Slack, Discord, Teams, Google Chat), SMS, WhatsApp and push (FCM, Web Push).
Example: [`examples/modules/notify`](../../examples/modules/notify/).

Use it for messages **to people** (your users). To notify other **systems**, use [webhooks](webhooks.md); a
type can also go to the `webhook` channel to reach both.

## Install

```bash
nitrogen install postgresql   # optional: notifications in the database (ntf_* tables), sent in your transactions
nitrogen install identity     # optional: mounts the feed API behind sessions; identity's e-mails go through notify
nitrogen install notify
nitrogen make:notification order.shipped --mail --inapp --category orders
```

It adds `NOTIFY_SECRET` (random, only in `.env`), `NOTIFY_DEVELOPMENT=true` and `NOTIFY_APP_URL`, a
`Notify notify.Config` field in the config, `internal/notify/` (`types.go` with the catalog, `templates/`,
`setup.go`) and the call in `cmd/server/main.go`. With identity it mounts `/notifications`, declares
`notifications.manage` in `internal/auth/roles.go` and sets `identity.WithMailer(notify.AuthMailer)`: sign-up,
verification and password e-mails become the required type `auth.message`. `SMTP_URL`/`SMTP_FROM` are shared
with identity; without them e-mails are written to the log.

## Wiring

```go
//go:embed templates
var templates embed.FS

var Types = notify.Define(templates,
    notify.Type("invoice.paid", notify.Category("billing"), notify.Channels(notify.Mail, notify.InApp),
        notify.Sample(Invoice{Number: "A-1", Amount: 4200})),
    notify.Type("security.alert", notify.Channels(notify.Mail), notify.Required()),
    notify.Type("comment.created", notify.Channels(notify.Mail, notify.InApp), notify.Digest(15*time.Minute)),
)

sender, _ := cfg.Notify.MailSender()           // SMTP_URL, or the log
n, err := notify.New(cfg.Notify,
    notify.WithTypes(Types),
    notify.WithMail(sender),
    notify.WithStore(sqlstore.New(db)),          // default: memory; sqlstore.Migrate(ctx, db) creates ntf_*
    notify.WithResolver(accounts),               // id → e-mail, phone, name, locale, at delivery time
)
n.Mount(app, "/notifications", notify.Use(id.Middleware()), notify.RecipientOf(recipientOf))
go n.Start(ctx)                                  // dispatcher: workers + maintenance

// in a use case, in the same transaction as the business change
err = db.InTx(ctx, func(ctx context.Context) error {
    if err := invoices.MarkPaid(ctx, inv); err != nil {
        return err
    }
    _, err := n.Send(ctx, "invoice.paid", notify.To(inv.OwnerID), inv, notify.Key(inv.ID))
    return err
})
```

- **Outbox.** `Send` inside `db.InTx` writes the notification and its deliveries with the business change. In-app
  items due now are written in the same transaction and pushed to open streams after the commit.
- **Recipients.** `notify.To(ids...)` names accounts; the `Resolver` fills e-mail, phone, name and locale when
  delivering. A `Recipient{Email: …}` without id is a plain contact (no feed, no preferences).
- **Options.** `notify.Key(k)` (idempotent per tenant × recipient × type), `SendAt(t)`, `Tenant(id)`,
  `Locale("pt-BR")`, `Via(notify.Mail)`.
- **Types.** Dotted lower case; the category (default: the first part) groups preferences. `Required()` types
  ignore opt-outs and carry no unsubscribe link: security and transactional messages only. `Sensitive()` types
  (sign-in, verification and reset links; the generated `auth.message`) keep their data sealed at rest with
  `NOTIFY_SECRET` and open it only to render a delivery; they have no `InApp` channel and no digest.
  `Digest(window)` folds a recipient's messages within the window into one on external channels.

## Templates

One directory per type, one file per channel part, and a directory per locale overriding any of them:

```
templates/invoice.paid/mail.subject.txt   Invoice {{.Data.Number}} paid
templates/invoice.paid/mail.txt           Hi {{.Recipient.Name}}, {{money .Data.Amount "BRL"}} received.
templates/invoice.paid/mail.html          optional; html/template, escaped
templates/invoice.paid/inapp.txt          first line: title; the rest: body
templates/invoice.paid/url.txt            {{.Link "/invoices" .Data.Number}}
templates/invoice.paid/pt-BR/mail.subject.txt
```

Other parts: `chat.txt`, `sms.txt`, `push.txt` (title + body), `whatsapp.txt` (one template parameter per line).
Templates see `.Data` (decoded into the sample's type), `.Recipient`, `.Items` (digests), `.Locale`, `.AppURL`,
`.Link`, and the functions `money` (minor units), `date` and `url`. Locales fall back `pt-BR` → `pt` → root;
`pt`, `es`, `de`, `fr`… use a decimal comma and day-first dates. `New` renders every template against its sample
with `missingkey=error`: a typo fails at boot, not at 3 a.m.

## Channels

| Channel | Configure | Notes |
| --- | --- | --- |
| `mail` | `notify.WithMail(cfg.MailSender())` or `mail.SMTP{…}` | STARTTLS required off loopback; `List-Unsubscribe` + one-click POST (RFC 8058) |
| `inapp` | built in | feed, unread count, stream |
| `chat` | built in; targets per tenant via the API | Slack, Discord, Teams, Google Chat incoming webhooks; once per `Send` and tenant |
| `sms` | `notify/twilio` | E.164 numbers |
| `whatsapp` | `notify/whatsapp` | approved templates mapped per type |
| `push` | `notify.WithPush(fcm.New(…), webpush.New(…))` | devices registered by the app or browser |
| `webhook` | `Hooks.OnWebhook` | link it to `wh.Publish` |
| `log` | built in | development |

`New` refuses a type whose channel is not configured. A channel error is retried (`NOTIFY_SCHEDULE`, default
30s, 2m, 10m, 1h, 6h, with jitter); `notify.Permanent(err)` stops at once. Push devices the service no longer
knows (`ErrDeviceGone`) are removed.

## HTTP API

`Mount(app, prefix, …)` registers, for the signed-in recipient (`RecipientOf` returns tenant and id):

| Route | |
| --- | --- |
| `GET /` | feed, newest first: `?unread=true&limit=20&cursor=…` |
| `GET /unread-count` · `POST /read-all` · `POST /:id/read` · `DELETE /:id` | read state, archive |
| `GET /stream` | SSE: `unread_count`, `notification`, `ping`; up to `NOTIFY_MAX_STREAMS` per recipient; with `notify.StreamCheck(id.SessionCheck)` (generated with identity) it ends with an `error` event at the next heartbeat once the session does (logout, revocation, account disabled) |
| `GET /preferences` · `PUT /preferences` | `{"preferences":[{"category":"billing","channel":"mail","enabled":false}]}` |
| `GET /devices` · `POST /devices` · `DELETE /devices/:id` · `GET /devices/config` | push devices; config lists kinds and the VAPID key |
| `GET`/`POST /unsubscribe?token=…` | public: the signed link of each e-mail |

With `TenantOf` + `AuthorizeWith` (identity: `notifications.manage`) it adds the tenant's admin routes:
`GET/POST /chat-targets`, `DELETE /chat-targets/:id`, `GET /deliveries?status=&channel=&type=&recipient_id=`
and `POST /deliveries/:id/resend`. Call `n.CloseStreams()` before shutting the server down, or shutdown waits
for open streams (the generated setup does it on SIGINT/SIGTERM).

Several replicas: `notify.WithRelay(redisrelay.New(rdb))` forwards feed events so a stream on one replica sees a
notification sent by another.

## Security

- `NOTIFY_SECRET` (≥ 32 bytes) seals chat URLs and device tokens at rest (AES-GCM, row id as AAD) and signs the
  unsubscribe tokens. Keep it stable and secret.
- Chat targets and Web Push endpoints are called through the SSRF-safe client of `webhooks/safehttp`: public
  addresses and the known service hosts only (`NOTIFY_DEVELOPMENT=true` allows local ones; never in
  production). Stored errors never carry URLs or credentials; the admin API shows only the host.
- Feed routes take the recipient from the session only: an id in the URL is checked against it (no IDOR).
- Template output is escaped in `mail.html`; headers are checked for CR/LF; subjects are one line.
- Rate limit per recipient and external channel (`NOTIFY_RATE_LIMIT`, default 20 per hour); the excess is
  skipped, and digests avoid reaching it. Each send takes one of the recipient's slots (`ntf_rate_slots`)
  atomically, so any number of workers and replicas stay within it; a failed attempt gives its slot back.
- Retention: notifications, deliveries and feed items older than `NOTIFY_RETENTION` (90 days) are purged.
- `Sensitive()` types (identity's `auth.message`) keep their data sealed at rest; with
  `StreamCheck(id.SessionCheck)` a feed stream ends within one heartbeat of its session.
- Covered by `TestSecurityEscaping`, `TestSecuritySensitiveData`, `TestSecurityMoneyRange`, `TestStreamCheck`,
  `FuzzTemplateData`, `FuzzUnsubscribeToken`, `mail: FuzzRenderHeaders`, `notifytest.StoreSuite/SendSlots`,
  `sqlstore: TestDispatchersOnPostgres`, and the app suites of `examples/apps/saas` (`TestXSS`, `TestCRLF`,
  `TestUnsubscribeTokens`, `TestLimits`, `TestResetTokenThroughNotify`, `TestDisabledAccountLosesFeedAndStream`).

## Testing

`notify/notifytest` gives a kit with a fake clock, a capturing mailer and an event recorder:

```go
k := notifytest.New(t, Types)
_, _ = k.Send(ctx, "invoice.paid", notify.To("u1"), inv)
k.Flush(t)                       // delivers what is due at the kit's clock
mail := k.Mailer.Emails()[0]
k.Clock.Advance(time.Hour)       // digests, retries
```

`notifytest.StoreSuite(t, newStore)` checks a custom `Store`; `notifytest.NewSMTPServer` is a local SMTP server.
