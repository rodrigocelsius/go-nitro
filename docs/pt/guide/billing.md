# Cobrança (`billing`)

**Idioma:** [English](../../guide/billing.md) · [Português](billing.md)

Cobrança por assinatura para apps go-nitro:

- catálogo de planos no código, com preços mensais/anuais, teste grátis, recursos e limites;
- uso medido;
- faturas emitidas no fim do período, com cupons, créditos e cobranças avulsas;
- cobrança por um provedor de pagamento, com novas tentativas (dunning) e suspensão;
- entitlements que protegem rotas;
- API do dono, API dos operadores e webhooks dos provedores.

Dinheiro é sempre `int64` em centavos (`49_00` é R$ 49,00). Dados de cartão nunca chegam ao app: as páginas de
pagamento são do provedor. Exemplo: [`examples/modules/billing`](../../../examples/modules/billing/).

## Instalação

```bash
nitrogen install postgresql   # opcional: cobrança no banco (tabelas bil_*)
nitrogen install identity     # opcional: monta /billing e /admin/billing atrás da sessão
nitrogen install notify       # opcional: faturas, falhas de pagamento e fim do teste por e-mail
nitrogen install webhooks     # opcional: invoice.* e subscription.* para os endpoints do dono
nitrogen install billing --provider manual   # ou stripe, asaas, mercadopago
```

Ele adiciona:

- no `.env`: `BILLING_CURRENCY`, `BILLING_APP_URL`, `BILLING_DEVELOPMENT` e as chaves do provedor;
- o campo `Billing billing.Config` na config;
- `internal/billing/plans.go` (catálogo);
- `internal/billing/setup.go` (store, provedor, rotas, rodada);
- a chamada `billing.Setup(…)` em `cmd/server/main.go`.

Com identity, declara `billing.read`, `billing.manage` e `billing.admin` em `internal/auth/roles.go`. Conceda
read/manage aos papéis que pagam. A configuração no painel de cada provedor está em
[`billing/PROVIDERS.md`](../../../modules/billing/PROVIDERS.md).

## Catálogo

```go
var Plans = billing.Define(
    billing.Plan("free", billing.Default(), billing.Limits{"projects": 1}),
    billing.Plan("pro",
        billing.Monthly("BRL", 49_00), billing.Yearly("BRL", 490_00), billing.Trial(14),
        billing.Features("export"), billing.Limits{"projects": -1},           // -1: ilimitado
        billing.Metered("api_calls", "call", billing.PerUnit("BRL", 1_000), // micros por unidade
            billing.Included(10_000)),
    ),
)
```

O catálogo é verificado no boot. Um preço novo cria uma nova versão de preço; as assinaturas atuais mantêm a
delas até trocarem de plano.

## Ligação

```go
b, err := billing.New(cfg.Billing,
    billing.WithPlans(Plans),
    billing.WithProvider(&asaas.Provider{APIKey: os.Getenv("ASAAS_API_KEY"), WebhookToken: os.Getenv("ASAAS_WEBHOOK_TOKEN")}),
    billing.WithStore(sqlstore.New(db)),      // padrão: memória; sqlstore.Migrate(ctx, db) cria bil_*
    billing.WithOwnerOf(ownerOf),             // quem paga: tenant (padrão) ou conta
    billing.WithHooks(billing.Hooks{OnEvent: onEvent}),
)
b.Mount(app, "/billing", billing.Use(id.Middleware()), billing.AuthorizeWith(authorize))
b.MountAdmin(app, "/admin/billing", billing.Use(id.Middleware()), billing.AuthorizeWith(authorize),
    billing.Sudo(id.RequireSudo()))
go b.Start(ctx) // a rodada (a cada BILLING_ROUND_INTERVAL) e a entrega de eventos
```

A **rodada** fecha os períodos vencidos, emite faturas, cobra e faz o dunning. Qualquer número de réplicas pode
rodá-la:

- um lease admite uma rodada por vez;
- cada fatura é reivindicada antes da cobrança;
- cada cobrança leva uma chave de idempotência por fatura e tentativa.

O cliente nunca é cobrado duas vezes. As mudanças de um mesmo dono (assinar, trocar de plano, cancelar, retomar,
cupom, faturar agora) também rodam uma por vez: cada uma trava antes a linha do cliente (`Store.LockOwner`), então
um cupom disparado por várias requisições ao mesmo tempo é resgatado uma vez.

## Protegendo rotas

```go
app.Post("/projects", create, auth, b.RequireActive(), b.Within("projects", countProjects))
app.Get("/export", export, auth, b.Require("export"))
```

- `RequireActive` responde 402 `PAYMENT_REQUIRED` a donos suspensos. Quem está em atraso mantém o acesso
  enquanto as tentativas correm.
- `Require` responde 403 `PLAN_UPGRADE_REQUIRED`, indicando um plano que tem o recurso.
- `Within` responde 403 `PLAN_LIMIT_REACHED`.

`b.Of(c)` devolve o plano, os recursos, os limites e a situação do dono atual, com cache curto.

## Uso medido

```go
recorded, err := b.RecordUsage(ctx, owner, "api_calls", 1_000, requestID) // milésimos; chave: uma vez só
```

- A quantidade deve ser positiva e tem teto por chamada (`BILLING_MAX_USAGE`).
- Uma chave repetida é ignorada.
- Um limite de gasto (`SetSpendLimit`) barra o uso acima dele.

## Rotas

| Rota | Permissão |
|------|-----------|
| `GET /billing/plans` | pública |
| `GET /billing`, `/billing/invoices[/:id]`, `/billing/usage` | `billing.read` |
| `POST /billing/subscription[/cancel\|/resume]` (`?preview=1` mostra a cobrança), `PUT /billing/customer`, `POST /billing/coupon`, `/billing/payment-method`, `/billing/invoices/:id/pay` | `billing.manage` |
| `POST /billing/webhooks/:provider` | assinatura do provedor |
| `/admin/billing/*`: clientes, limites de gasto, faturas, cupons, a rodada | `billing.admin` |
| `POST /admin/billing/…/credits`, `…/charges`, `…/mark-paid`, `…/void`, `…/refund`, `/admin/billing/coupons` | `billing.admin` + sudo, auditadas |

A fatura de outro dono responde 404.

## Eventos

`OnEvent` recebe estes eventos ao menos uma vez, depois do commit. Torne-o idempotente por `Event.ID`.

- `invoice.finalized`, `invoice.paid`, `invoice.payment_failed`, `invoice.voided`;
- `subscription.created`, `.changed`, `.canceled`, `.trial_will_end`;
- `customer.status_changed`, `customer.spend_limit_reached`;
- `payment.refunded`;
- `billing.audit`.

O `setup.go` gerado os repassa ao notify e aos webhooks quando estão instalados.

## Segurança

- **Webhooks:**
  - a notificação de cada provedor é verificada: assinatura HMAC, ou token mais reconsulta na API do provedor;
  - cada id de evento é aplicado uma vez;
  - valor ou moeda pagos diferentes da fatura são auditados e ignorados;
  - o corpo tem limite de 256 KiB.
- **Redirecionamentos:** as URLs de retorno precisam estar sob `BILLING_APP_URL`; sem ela, só o modo de desenvolvimento (`BILLING_DEVELOPMENT=true`) aceita uma URL própria.
- **Cupons:** depois de 10 códigos errados por dono por hora, os códigos de cupom são recusados.
- **Admin:** ações com dinheiro exigem sudo (confirmação recente de senha; chaves de API nunca passam) e
  gravam um evento de auditoria.
- **Segredos:** as chaves dos provedores vêm só do ambiente e nunca vão para o log.
- **Desenvolvimento:** `BILLING_DEVELOPMENT=true` (atalhos `+pay`/`+fail` do provedor manual) deve ser false
  em produção.
- **Cobertura:** `TestSecurityBusinessLogic` (ida e volta de plano, cupons, limites do período, entitlements
  depois de downgrade e suspensão), `FuzzManualWebhook`, `stripe: FuzzWebhook`, `asaas: FuzzWebhook`,
  `mercadopago: FuzzVerify`, `domain: FuzzInvoice`, `FuzzProrateRoundTrip`, `sqlstore: TestRaceCoupons`,
  `TestRacePaymentNotifications`, `TestRaceRounds` e as suítes do app `examples/apps/saas`
  (`TestPaymentNotificationForgery`, `TestOpenRedirect`, `TestBillingEventsReachOnlyTheirOwner`,
  `TestBillingAdminAcrossTenants`).
