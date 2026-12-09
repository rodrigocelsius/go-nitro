# S1 — Modelo de ameaças

- [x] Diagrama de fluxo de dados do app completo (identity + webhooks + notify + billing): fronteiras de confiança (internet, provedores de pagamento, endpoints de clientes, SMTP/SMS/push, banco, Redis).
- [x] STRIDE por componente e por integração (ex.: evento de billing → webhook do cliente; e-mail do identity pelo notify; webhook do provedor → fatura paga → entitlement liberado).
- [x] Inventário de segredos (identity, webhooks, notify, provedores) com rotação, armazenamento e impacto de vazamento.
- [x] Lista priorizada de casos de teste que alimenta S2 e S3.

## Notas

- Documento: [`docs/security/threat-model-modules.md`](../../security/threat-model-modules.md) (em inglês, como os demais de `docs/security`).
- DFD em Mermaid com sete fronteiras de confiança (TB1–TB7): internet, provedores de pagamento, URLs de clientes, APIs dos provedores, canais, banco/Redis e a cola entre módulos (P2).
- STRIDE em duas tabelas:
  - por componente (identity, webhooks, notify, billing), com a mitigação e os testes de cada ameaça;
  - por integração: billing → webhooks, identity → notify, webhook do provedor → entitlement, desativação de conta → feed/SSE, billing → e-mail.
- Inventário de 13 grupos de segredos com armazenamento, rotação e impacto. `WEBHOOKS_SECRET` e `NOTIFY_SECRET` não giram no lugar porque selam dados; isso fica registrado.
- 24 casos priorizados (`T-01`…`T-24`, P1 dinheiro ou tomada de conta, P2 dados entre tenants ou SSRF, P3 abuso), cada um com a fase que o implementa.
- Afirmações conferidas no código:
  - TOTP selado com AES-GCM;
  - `MaxStreams` por destinatário;
  - o token de descadastro não expira (intencional; T-08 ajustado);
  - `Delivery` não expõe corpo.
- Questão aberta levada para S2 (T-16): o texto do e-mail do identity, com o link de reset, fica nos dados da notificação em `ntf_*` até a retenção.
- O relatório final terá o nome `docs/security/2026-12-modules.md`, pela data em que é escrito.

## Conclusão

- Status: ✅
- Commit: `(este commit)`
