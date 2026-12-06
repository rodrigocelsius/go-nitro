# B5 — Provedores brasileiros

Cada provedor tem seu commit dentro da fase.

- [ ] `billing/asaas`: clientes, cobranças PIX (QR + copia e cola), boleto e cartão (página do Asaas), assinatura de cartão salvo; webhook com `asaas-access-token` em tempo constante + reconsulta da cobrança; sandbox por URL configurável.
- [ ] `billing/mercadopago`: Checkout Pro / pagamentos PIX e boleto; webhook `x-signature` (HMAC de id, request-id, ts) + reconsulta do pagamento; notificações sem assinatura (QR) só pela reconsulta.
- [ ] Testes com servidores falsos e vetores de assinatura; documentação de configuração no painel de cada provedor.

## Conclusão

- Status: ⬜
- Commits: —
