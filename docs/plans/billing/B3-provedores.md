# B3 — Provedores (manual, Stripe)

- [x] Interface `Provider` (seção 5.3) com `WebhookRequest` (cabeçalhos, query, corpo cru).
- [x] `billing/manual`: marcar paga pelo admin, webhook HMAC (`X-Billing-Signature`), `+pay`/`+fail` só em desenvolvimento.
- [x] `billing/stripe` por `net/http`: Customer, Checkout `setup`, PaymentIntent fora da sessão com `Idempotency-Key` por fatura × tentativa, Customer Portal, reembolso, webhook `Stripe-Signature` com tolerância.
- [x] Rota `POST /billing/webhooks/:provider`: corpo limitado, verificação, idempotência por id do evento, valor/moeda conferidos com a fatura, resposta rápida.
- [x] Testes: servidor falso, `stripe-mock` opcional (`STRIPE_MOCK_URL`), assinaturas inválidas/antigas/repetidas, valor divergente recusado.

## Notas

- Assinatura compartilhada em `billing/internal/sig`: `t=<unix>,v1=<HMAC-SHA256 de "<t>.<corpo>">`, tolerância de
  5 min, vários `v1` (rotação de segredo), cabeçalho limitado a 4 KiB; `FuzzVerify`.
- `billing/manual`: `X-Billing-Signature` no esquema acima (o timestamp impede replay fora da janela; o id
  impede dentro dela). Corpo `{id, invoice_id, paid, amount, currency, reference, error}`; pagamento sem
  valor e moeda é recusado. `+pay`/`+fail` só com `Development`; fora dele a fatura fica aberta com `PayURL`.
- `billing/stripe`: Customer com chave `customer-<id>`, Checkout `setup`, Customer Portal (`PortalURL`, também
  usado como `PaymentURL`), PaymentIntent fora da sessão com `Idempotency-Key` `invoice-<id>-<tentativa>`. Um
  PaymentIntent ainda em andamento (`ProviderRef`) é consultado antes de criar outro — as chaves do Stripe
  expiram em 24 h e o reenvio do dia seguinte poderia cobrar duas vezes. Recusa (`card_error`/402) é falha de
  pagamento; erro de rede/5xx não. Reembolso com chave `refund-<id>-<já reembolsado>-<valor>`. Webhook lê
  `payment_intent.succeeded` (valor `amount_received` e moeda) e `payment_intent.payment_failed`.
- Serviço: falha do provedor (rede, 5xx, resposta ilegível) não conta tentativa nem gera dunning; a mesma
  tentativa é refeita em 1 h com a mesma chave de idempotência.
- Rota `MountWebhooks(app, "/billing")` → `POST /billing/webhooks/:provider`: nome validado, corpo até 256 KiB
  (413), cabeçalhos/query/corpo copiados dos buffers do fasthttp, 401 assinatura, 422 corpo, 404 provedor
  desconhecido, 200 para replay, 500 quando não aplicou (o provedor reenvia).
- Testes: servidor falso do Stripe (idempotência, recusa, queda, sem cartão, pagamento em andamento,
  reembolso, setup/portal), fluxo do billing sobre ele (queda → retentativa sem dunning → paga; webhook
  posterior sem efeito), `stripe-mock` opcional por `STRIPE_MOCK_URL`; rota HTTP com valor menor (auditado,
  fatura aberta), assinatura inválida, corpo inválido, provedor desconhecido, nome com `..`, corpo grande e
  três replays (um só `invoice.paid`).

## Conclusão

- Status: ✅
- Commit: `(este commit)`
