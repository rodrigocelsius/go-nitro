# B2 — Serviço

- [x] Catálogo `Define`/`Plan`/`Monthly`/`Yearly`/`Trial`/`Features`/`Limits`/`Metered`, validado no boot; versões de preço.
- [x] Clientes por dono (tenant/conta), moeda fixa na criação.
- [x] Assinaturas: criar com teste grátis, trocar com proporcional e prévia, cancelar no fim/imediato (crédito), retomar, período de graça.
- [x] Uso medido idempotente (`RecordUsage` com `Key`), cobranças avulsas, `InvoiceNow`.
- [x] Rodada: fechar períodos, emitir faturas numeradas, cobrar, dunning (1, 3, 5, 7 dias → `suspended`), limite de gasto, aviso de fim de teste; lease para uma réplica.
- [x] Eventos (seção 5.5) por outbox, entregues a `Hooks.OnEvent` depois do commit.
- [x] `MemoryStore` com transação; `billingtest` (relógio, provedor falso).
- [x] Testes do fluxo completo portados do pgharbor (`flow_integration_test`) com relógio falso; duas rodadas concorrentes sem fatura/cobrança dupla.

## Notas

- Catálogo: `Define(Plan(name, Monthly, Yearly, Trial, Features, Limits{...}, Metered(meter, unit, PerUnit, Included), Default, Title))`;
  `New` recusa erros (nome, plano repetido, dois `Default`, padrão pago, teste em plano grátis, moeda inválida,
  medidor sem preço ou em moeda que o plano não tem). Preços sincronizados no primeiro uso com chaves
  `plan:<plano>:<intervalo>` e `meter:<plano>:<medidor>`; valor alterado cria preço novo e arquiva o antigo.
- Assinaturas: `Subscribe` (teste só na primeira assinatura do cliente), `ChangePlan` com `Preview()` (mesma
  transação, desfeita), `Seats`, `WithCoupon`; troca de intervalo agendada para o fim do período
  (`PendingPlan`/`PendingInterval`); `Cancel` no fim ou imediato com crédito proporcional; `Resume`.
  Período de graça: `past_due` mantém o acesso durante as retentativas; `suspended` após a última.
- Rodada (`RunRound`, lease `round` por réplica): aviso de fim de teste, fechamento de períodos (fatura
  numerada `INV-AAAA-NNNNNN`, conflito de período já faturado ignorado), cobrança com `ClaimInvoice`;
  `Start` roda a rodada a cada `RoundInterval` e entrega eventos ao acordar pelo commit.
- Webhooks: evento processado uma vez por id, só para fatura aberta, do provedor do cliente e com valor e moeda
  iguais ao total (divergência vira `billing.audit` `payment.mismatch`).
- Admin: `MarkPaid`, `Void` (incobrável), `Refund`, `GrantCredit`, `CreateCoupon`, `AddCharge` — auditados.
  Cupom: 10 códigos errados por dono em 1 h → `TOO_MANY_ATTEMPTS`.
- `MemoryStore`: undo log por transação (padrão do notify); a sequência de faturas não volta se outra
  fatura já pegou o número seguinte (achado pelo teste concorrente). `billingtest`: `Clock`, `Provider`
  (idempotente por fatura × tentativa), `Events`, `StoreSuite`.
- Testes: mensal, uso medido + teste grátis + aviso, sem segundo teste, troca com prévia e de intervalo,
  cancelamento, dunning até `suspended` e reativação, webhook (forjado, valor menor, replay), cupons/créditos/
  cobranças, limite de gasto, 16 rodadas concorrentes em duas réplicas + `InvoiceNow` paralelo sem cobrança
  dupla, reentrega de eventos com erro e pânico. `-race -count=20` limpo; cobertura 78 %.

## Conclusão

- Status: ✅
- Commit: `(este commit)`
