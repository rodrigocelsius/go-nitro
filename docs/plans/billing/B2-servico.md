# B2 — Serviço

- [ ] Catálogo `Define`/`Plan`/`Monthly`/`Yearly`/`Trial`/`Features`/`Limits`/`Metered`, validado no boot; versões de preço.
- [ ] Clientes por dono (tenant/conta), moeda fixa na criação.
- [ ] Assinaturas: criar com teste grátis, trocar com proporcional e prévia, cancelar no fim/imediato (crédito), retomar, período de graça.
- [ ] Uso medido idempotente (`RecordUsage` com `Key`), cobranças avulsas, `InvoiceNow`.
- [ ] Rodada: fechar períodos, emitir faturas numeradas, cobrar, dunning (1, 3, 5, 7 dias → `suspended`), limite de gasto, aviso de fim de teste; lease para uma réplica.
- [ ] Eventos (seção 5.5) por outbox, entregues a `Hooks.OnEvent` depois do commit.
- [ ] `MemoryStore` com transação; `billingtest` (relógio, provedor falso).
- [ ] Testes do fluxo completo portados do pgharbor (`flow_integration_test`) com relógio falso; duas rodadas concorrentes sem fatura/cobrança dupla.

## Conclusão

- Status: ⬜
- Commit: —
