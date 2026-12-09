# Payment providers: setting them up

Every provider talks to its API over `net/http`, and card data never reaches the app.
Webhooks arrive at `POST <prefix>/webhooks/<provider>` (`MountWebhooks`, or `Mount`). Each
notification is checked by the provider and then by billing:

- the event id is processed once;
- only open invoices change;
- only the customer's own provider counts;
- a paid amount and currency that differ from the invoice are audited and ignored.

| Provider | Package | Payment | Webhook check |
|----------|---------|---------|---------------|
| `manual` | `billing/manual` | operator (`MarkPaid`) or your own systems | `X-Billing-Signature` (HMAC of `t.body`, 5 min) |
| `stripe` | `billing/stripe` | saved card, charged off-session | `Stripe-Signature` (5 min) |
| `asaas` | `billing/asaas` | PIX, boleto, card on Asaas's page; then the saved card | `asaas-access-token` + API lookup |
| `mercadopago` | `billing/mercadopago` | Checkout Pro (PIX, boleto, card) | `x-signature` + API lookup |

## Manual

```go
&manual.Provider{Secret: os.Getenv("BILLING_MANUAL_SECRET"), PayURL: appURL + "/billing/pay"}
```

To settle an invoice, POST JSON like the following and sign it with `provider.Sign(body)`:

```json
{"id": "<unique>", "invoice_id": "inv_…", "paid": true, "amount": 4900, "currency": "BRL", "reference": "PIX E2E…"}
```

Set `Development: true` only in development: then names or e-mails containing `+pay` or
`+fail` decide how the charge ends.

## Stripe

1. **Developers → API keys:** copy the secret key to `STRIPE_SECRET_KEY`. Use a test key until
   go-live.
2. **Developers → Webhooks → Add endpoint:**
   - set the URL to `https://<app>/billing/webhooks/stripe`;
   - select the events `payment_intent.succeeded` and `payment_intent.payment_failed`;
   - copy the signing secret to `STRIPE_WEBHOOK_SECRET`.
3. **Settings → Billing → Customer portal:** enable the portal. `PaymentURL` and `PortalURL`
   send customers there to change their card.
4. **Testing:** run `stripe listen --forward-to localhost:8080/billing/webhooks/stripe`, or run
   the tests against `stripe-mock` with `STRIPE_MOCK_URL`.

## Asaas

1. **Integrações → Chave de API:** copy the key to `ASAAS_API_KEY`. In the sandbox, set
   `BaseURL: asaas.Sandbox`.
2. **Integrações → Webhooks → Adicionar:**
   - set the URL to `https://<app>/billing/webhooks/asaas`;
   - use API version v3;
   - turn on the payment events (`PAYMENT_RECEIVED`, `PAYMENT_CONFIRMED`, `PAYMENT_OVERDUE`);
   - choose a long random **token de autenticação** and copy it to `ASAAS_WEBHOOK_TOKEN`.

   Asaas does not sign the body. The token is compared in constant time, and the payment is
   always read back from the API, which is the only source of its state and value.
3. Each invoice attempt becomes an Asaas payment with `externalReference` `<invoice>:<attempt>`,
   so a retry finds the same payment instead of creating another.
   - The customer pays on `invoiceUrl`. For PIX, `PixQRCode(ctx, invoice.ProviderRef)` returns
     the QR image and the copy-and-paste code.
   - After a card payment, later invoices are charged to that card's token at once.
4. Set the customer's CPF/CNPJ (`CustomerInput.TaxID`). Asaas requires it for boleto and PIX.

## Mercado Pago

1. **Suas integrações → Credenciais:** copy the access token to `MERCADOPAGO_ACCESS_TOKEN`. Use
   the test credentials until go-live.
2. **Webhooks → Configurar notificações:**
   - set the URL to `https://<app>/billing/webhooks/mercadopago`;
   - select the **Pagamentos** event;
   - copy the **assinatura secreta** to `MERCADOPAGO_WEBHOOK_SECRET`.

   Set `NotificationURL` to the same URL. The checkout then sends notifications even when the
   panel is not set up.
3. Checking notifications:
   - A notification with `x-signature` must match the HMAC of `id:<data.id>;request-id:<x-request-id>;ts:<ts>;`.
   - A notification without one is accepted only as a hint, because the payment is always looked
     up in the API.
   - `RequireSignature: true` refuses unsigned notifications.
4. Each invoice attempt is a Checkout Pro preference with `external_reference`
   `<invoice>:<attempt>`. It expires at the invoice's due date. If no payment arrives by then, the
   attempt fails and dunning continues.
