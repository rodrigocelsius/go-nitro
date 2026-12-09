# notify

Notifications with the [`notify`](../../../docs/guide/notify.md) module, on top of [`identity`](../../../docs/guide/identity.md).

- `POST /messages {"to": accountID, "text": …}` sends `message.received` to another account: e-mail plus an
  in-app item in their feed. `Accounts` resolves account ids to e-mail and name at delivery time.
- The feed is mounted at `/notifications` behind identity's session: list, unread count, mark read,
  preferences, and a live stream (SSE) at `/notifications/stream`.
- identity's own e-mails (verification, password reset…) go through notify as the required type
  `auth.message` (`AuthMailer`): queued, retried, and listed with the other deliveries.
- Templates in `templates/<type>/` (`mail.subject.txt`, `mail.txt`, `mail.html`, `inapp.txt`), with `pt/`
  overrides; checked against each type's sample at boot.
- Memory by default, or SQLite/Postgres with `NITRO_DB_DRIVER` (`identity/sqlstore`, `notify/sqlstore`).

```bash
IDENTITY_SECRET=$(openssl rand -hex 32) NOTIFY_SECRET=$(openssl rand -hex 32) \
IDENTITY_APP_URL=http://localhost:8080 NOTIFY_APP_URL=http://localhost:8080 \
NITRO_ENV=development go run .     # without SMTP_URL the e-mails are written to the log

curl -X POST localhost:8080/auth/register -H 'content-type: application/json' \
  -d '{"email":"ana@example.com","password":"correct horse battery","name":"Ana"}'
# the verification link is in the log; then log in and:
curl -N localhost:8080/notifications/stream -H "Authorization: Bearer $TOKEN"
go test .
```
