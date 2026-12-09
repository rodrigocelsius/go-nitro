# B5 — Provedores brasileiros

Cada provedor tem seu commit dentro da fase.

- [x] `billing/asaas`: clientes, cobranças PIX (QR + copia e cola), boleto e cartão (página do Asaas), assinatura de cartão salvo; webhook com `asaas-access-token` em tempo constante + reconsulta da cobrança; sandbox por URL configurável.
- [x] `billing/mercadopago`: Checkout Pro / pagamentos PIX e boleto; webhook `x-signature` (HMAC de id, request-id, ts) + reconsulta do pagamento; notificações sem assinatura (QR) só pela reconsulta.
- [x] Testes com servidores falsos e vetores de assinatura; documentação de configuração no painel de cada provedor.

## Notas

- `billing/asaas`: `access_token` + `User-Agent`; cliente achado por `externalReference` antes de criar;
  cada tentativa é uma cobrança `UNDEFINED` (o cliente escolhe PIX, boleto ou cartão na página do Asaas)
  com `externalReference` `<fatura>:<tentativa>`, procurada antes de criar outra (o Asaas não tem chave de
  idempotência); cartão salvo = `creditCardToken` do último pagamento confirmado por cartão do cliente,
  achado pela API (nada guardado no app); `PixQRCode`; vencida (`OVERDUE`) é falha; reembolso parcial.
  Webhook: token em tempo constante, só eventos `PAYMENT_*`, estado e valor sempre relidos pela API (o
  corpo nunca decide); estados que não são pagamento nem vencimento são ignorados. `BaseURL` = `asaas.Sandbox`.
- `billing/mercadopago`: Checkout Pro com `external_reference` `<fatura>:<tentativa>`, `X-Idempotency-Key`
  na preferência e no reembolso, expiração no vencimento; pagamento aprovado da tentativa (busca) liquida;
  vencido sem pagamento falha. Webhook: `x-signature` verificada quando presente (`RequireSignature` para
  exigir), id validado, pagamento relido pela API; id do evento `payment:<id>:<status>`; moeda com 2
  decimais.
- Valores em decimal sem ponto flutuante (`internal/sig.Decimal`/`ParseDecimal`, recusa expoente e mais
  de 2 casas).
- Testes com servidores falsos: idempotência por tentativa, cartão salvo e recusado, queda sem vazar a
  chave, token errado/ausente, pagamento pendente na API apesar do corpo dizer pago, evento desconhecido,
  vetor HMAC do Mercado Pago calculado à parte, assinatura de outro id, não assinada com e sem
  `RequireSignature`, fluxo do billing (pago uma vez; valor divergente não paga).
- Configuração nos painéis: [`billing/PROVIDERS.md`](../../../billing/PROVIDERS.md).

## Conclusão

- Status: ✅
- Commits: `7e6964e` (Asaas), `(este commit)` (Mercado Pago, documentação)
