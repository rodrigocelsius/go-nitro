# B6 — CLI, docs e segurança

- [x] `nitrogen install billing [--provider manual|stripe|asaas|mercadopago]`: env, setup com store SQL, catálogo de exemplo, `Mount`/`MountAdmin`/`Start`, ligação com notify (e-mails de fatura, falha, fim de teste) e webhooks quando instalados; e2e até `go test`; `routes`/`openapi`.
- [x] Exemplo `examples/v1/billing` (planos free/pro, entitlements, provedor manual).
- [x] Guias `docs/guide/billing.md` + `docs/pt/guide/billing.md`; AGENTS/AI/PLAYBOOK.
- [x] Testes de segurança do módulo: webhook forjado/repetido/valor divergente por provedor, cobrança dupla concorrente, IDOR, brute force de cupom, overflow, uso negativo, escalada no admin, fuzz (fatura, parsing de webhooks), `govulncheck`.

## Notas

- `nitrogen install billing [--provider manual|stripe|asaas|mercadopago]` (`cmd/nitrogen/install_billing.go`):
  - `.env`/`.env.example` (`BILLING_*` e as chaves do provedor; segredos aleatórios só no `.env`);
  - `Billing billing.Config` na config;
  - `internal/billing/plans.go` (free/pro com trial, recurso, limite e medidor);
  - `internal/billing/setup.go`: `sqlstore.Migrate` com engine SQL; `Mount`/`MountAdmin` (sudo do identity, ator da sessão) com identity, só `MountWebhooks` sem; `Start` até o SIGTERM;
  - `billing.Setup(app, cfg[, db][, id][, ntf][, wh])` no `main` (guarda os valores de notify/webhooks em `ntf`/`wh`).
- Ligações geradas (P2: só no código do app):
  - com notify, os tipos `billing.invoice`, `billing.payment_failed` (Required) e `billing.trial_ending` com templates;
  - com webhooks, os eventos `invoice.*` e `subscription.*` no catálogo;
  - `onEvent` repassa com `Key(e.ID)`, idempotente;
  - com identity, `billing.read|manage|admin` em `roles.go`.
  - e2e com quatro combinações (memória/manual; postgres+identity+notify+webhooks/asaas; stripe; mercadopago), cada uma rodando tidy, build, vet e test.
- `nitrogen routes`/`openapi`: o scanner expande `Mount`, `MountAdmin` e `MountWebhooks` do billing. A detecção do receptor ficou estrita (`x := pkg.New(` ou `x *pkg.Tipo`) porque `b` e `nitrowh.Webhooks` na mesma linha confundiam os módulos. `TestBillingRouteTable` mantém as tabelas em sincronia com `routes.go`/`admin.go`.
- Exemplo `examples/v1/billing` (identity + billing, dono por conta, provedor manual). O teste cobre:
  - free: 1 projeto, sem export (403 com código);
  - assinatura pro em trial: tudo liberado;
  - anônimo recebe 401;
  - fatura de R$ 49,00 depois do trial;
  - notificação forjada recebe 401; a assinada paga; o replay não muda nada.
- Guias `docs/guide/billing.md` e `docs/pt/guide/billing.md`; `cli.md` (en/pt), índices de guias, `README.md`, `examples/v1/README.md`, `AGENTS.md`, `AI.md`, PLAYBOOK (en/pt).
- Segurança (`billing/security_test.go` e fuzz nos pacotes):
  - Webhook real do manual recusa: forjado, adulterado, outro segredo, sem assinatura e vencido (10 min).
  - Assinados mas divergentes (valor menor ou maior, `MaxInt64`, USD, fatura de outro cliente) não pagam e geram auditoria `payment.mismatch`.
  - Replay com o mesmo id é ignorado.
  - Cobrança dupla concorrente, IDOR, brute force de cupom, uso negativo/inflado e escalada no admin já estavam cobertos (`TestConcurrentRoundsChargeOnce`, `TestRoutesMatrix`, `TestCouponsCreditsCharges`, `TestSpendLimitAndUsageValidation`, `TestAdminMoneyNeedsSudo`; Postgres com duas réplicas em `sqlstore`).
- Overflow: novo `billing.MaxAmount` (10^13 centavos) em cobrança avulsa (±), crédito, limite de gasto e `amount_off` de cupom. Três cobranças no teto faturam sem estouro; reembolso negativo é recusado.
- Fuzz (15–20 s cada, sem falhas depois da correção): `FuzzManualWebhook`, `stripe.FuzzWebhook`, `mercadopago.FuzzVerify`, `sig.FuzzParseDecimal` (ida e volta), além dos existentes `FuzzVerify`/`FuzzInvoice`.
- Achado do fuzz: o Stripe aceitava `payment_intent.succeeded` com `amount_received` 0 e sem id. O núcleo já barrava pela divergência de valor, mas agora o provedor recusa o evento. A entrada ficou em `stripe/testdata` como regressão.
- govulncheck: só GO-2026-6859 (toolchain local 1.26.10, corrigido em 1.26.11).

## Conclusão

- Status: ✅
- Commit: `(este commit)`
