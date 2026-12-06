# B3 — Provedores (manual, Stripe)

- [ ] Interface `Provider` (seção 5.3) com `WebhookRequest` (cabeçalhos, query, corpo cru).
- [ ] `billing/manual`: marcar paga pelo admin, webhook HMAC (`X-Billing-Signature`), `+pay`/`+fail` só em desenvolvimento.
- [ ] `billing/stripe` por `net/http`: Customer, Checkout `setup`, PaymentIntent fora da sessão com `Idempotency-Key` por fatura × tentativa, Customer Portal, reembolso, webhook `Stripe-Signature` com tolerância.
- [ ] Rota `POST /billing/webhooks/:provider`: corpo limitado, verificação, idempotência por id do evento, valor/moeda conferidos com a fatura, resposta rápida.
- [ ] Testes: servidor falso, `stripe-mock` opcional (`STRIPE_MOCK_URL`), assinaturas inválidas/antigas/repetidas, valor divergente recusado.

## Conclusão

- Status: ⬜
- Commit: —
