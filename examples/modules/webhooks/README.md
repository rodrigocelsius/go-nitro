# webhooks

Outgoing and inbound webhooks with the [`webhooks`](../../../docs/guide/webhooks.md) module.

- An order API publishes `order.created` and `order.paid` (idempotent per order with `webhooks.Key`).
- The management API is mounted at `/webhooks` without identity: `TenantOf` and `AuthorizeWith` map API tokens
  (`TENANT_TOKENS=token:tenant,…`, tokens of 16+ characters) to tenants. With identity, the session gives the
  tenant and the permissions instead.
- `go run . receiver` is the other side: `webhooks.VerifyStandard` accepts only signed, fresh, unseen messages.
- Messages in memory, or in SQLite/Postgres with `NITRO_DB_DRIVER` (`webhooks/sqlstore`, migrated at boot).

```bash
# publisher
WEBHOOKS_SECRET=$(openssl rand -hex 32) WEBHOOKS_DEVELOPMENT=true \
TENANT_TOKENS=acme-token-0123456789:acme go run .

# register the receiver (the secret comes back once)
curl -X POST localhost:8080/webhooks/endpoints -H 'Authorization: Bearer acme-token-0123456789' \
  -H 'content-type: application/json' -d '{"url":"http://localhost:8081/hooks/orders"}'

# receiver, with that secret
PORT=8081 RECEIVER_SECRET=whsec_… go run . receiver

# an order: the receiver logs order.created
curl -X POST localhost:8080/orders -H 'Authorization: Bearer acme-token-0123456789' \
  -H 'content-type: application/json' -d '{"total":4200}'
curl localhost:8080/webhooks/messages -H 'Authorization: Bearer acme-token-0123456789'
go test .
```

`WEBHOOKS_DEVELOPMENT=true` allows the `http://localhost` receiver; in production endpoints must be public
`https://` URLs.
