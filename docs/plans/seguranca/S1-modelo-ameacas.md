# S1 — Modelo de ameaças

- [ ] Diagrama de fluxo de dados do app completo (identity + webhooks + notify + billing): fronteiras de confiança (internet, provedores de pagamento, endpoints de clientes, SMTP/SMS/push, banco, Redis).
- [ ] STRIDE por componente e por integração (ex.: evento de billing → webhook do cliente; e-mail do identity pelo notify; webhook do provedor → fatura paga → entitlement liberado).
- [ ] Inventário de segredos (identity, webhooks, notify, provedores) com rotação, armazenamento e impacto de vazamento.
- [ ] Lista priorizada de casos de teste que alimenta S2 e S3.

## Conclusão

- Status: ⬜
- Commit: —
