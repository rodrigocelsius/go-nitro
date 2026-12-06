# Plano: módulo `billing` — planos, assinaturas, uso medido e cobrança

> Módulo opcional `github.com/rodrigocelsius/go-nitro/billing/v2`: catálogo de planos com recursos e limites
> (entitlements), assinaturas mensais/anuais com teste grátis e troca proporcional, uso medido idempotente,
> cupons, créditos, faturas, cobrança de inadimplentes e provedores de pagamento (manual/PIX/boleto, Stripe,
> Asaas, Mercado Pago), embutido no app e ligado às contas/tenants do `identity`.

## Sumário

1. [O que já existe](#1-o-que-já-existe)
2. [Referências e concorrentes](#2-referências-e-concorrentes)
3. [Escopo](#3-escopo)
4. [Arquitetura](#4-arquitetura)
5. [Especificação](#5-especificação)
6. [Segurança](#6-segurança)
7. [DX](#7-dx)
8. [Fases](#8-fases)
9. [Testes](#9-testes)
10. [Riscos](#10-riscos)
11. [Fontes](#fontes)

## 1. O que já existe

**No go-nitro:** `nitro.Money` (unidades menores + moeda ISO 4217, formatação e parsing por locale), `scheduler/`,
`identity` (contas, tenants, `authz`), e — depois das fases anteriores — `webhooks` (eventos de saída,
verificação de entrada) e `notify` (e-mails de fatura). Nada de cobrança.

**Em `../Prod`:**

- **`pgharbor/modules/billing`** (Go, BLinq, ~6 900 linhas) — serviço de cobrança completo e testado: clientes
  por `external_id` em BRL/USD; preços por chave estável (`plan:pro`, `meter:compute_hours`) dos tipos
  `recurring`, `metered` (com unidades incluídas) e `one_time`, valores unitários em milionésimos da moeda;
  assinatura mensal única por cliente com teste, troca de itens proporcional e cancelamento no fim ou imediato
  (crédito do não usado); uso idempotente; limite de gasto; faturas no fim do período com recorrentes, excedente,
  avulsos, cupom e créditos; `invoice-now`; cupons (percentual/fixo; `once`/`repeating`/`forever`); créditos com
  validade; dunning (falha → `past_due`, novas tentativas em 1, 3, 5, 7 dias → `suspended`); Stripe (Checkout em
  modo `setup`, PaymentIntent fora da sessão com chave de idempotência por fatura e tentativa, webhook
  assinado) e manual (operador marca paga ou webhook HMAC); outbox → NATS. É a base a portar: domínio puro e
  casos de uso, trocando "serviço com token próprio" por "biblioteca dentro do app".
  Pontos a corrigir no porte: quantidade de uso em `float64` (passar a inteiro em milésimos), só ciclo mensal
  (acrescentar anual), sem catálogo de planos/entitlements, `ParseWebhook(payload, signature)` estreito demais para
  Asaas/Mercado Pago (que usam cabeçalhos e query diferentes).
- **`pulse/pulse-admin`** — planos com `Features map` e limites (`MemberLimit`, `HandleLimit`), intervalos mensal
  e anual, status `incomplete`/`expired`: confirma a necessidade de entitlements e intervalo anual.
- **`fluxbase` (domains)** — cliente Stripe por `net/http` (sem SDK), checkout, reembolso e verificação de
  assinatura: confirma que dá para não depender do `stripe-go`.

## 2. Referências e concorrentes

| Referência | O que tem | O que levar |
|------------|-----------|-------------|
| Laravel Cashier (Stripe/Paddle) | Billable no model, `subscription('default')->swap()`, trial, grace period, portal do provedor, webhooks tratados | DX: o dono (conta/tenant) é "billable"; período de graça após cancelamento |
| Rails Pay gem | Vários provedores atrás de uma interface | Interface de provedor única |
| Lago (Go + Ruby, AGPL) e Kill Bill (Java, Apache 2.0) | Plataformas completas: metering, planos, faturas, dunning, plugins | Modelo de dados e regras; não embutíveis — o módulo cobre o caso "SaaS que cobra os próprios clientes" sem subir outra plataforma |
| `stripe-go`, `nulllvoid/billow` (Go) | SDK oficial; biblioteca de assinaturas agnóstica e nova | Sem dependência: provedores por `net/http`, como pgharbor e fluxbase |
| Asaas | PIX, boleto, cartão; webhook autenticado por `asaas-access-token` (token escolhido na criação, sem assinatura do corpo); sem SDK Go oficial | Provedor brasileiro principal; comparar token em tempo constante e reconsultar a cobrança pela API antes de confiar |
| Mercado Pago | SDK Go oficial com validação de `x-signature` (`ts`, `v1` HMAC-SHA256 sobre id, request-id e ts); notificações de QR sem assinatura | Validar assinatura e reconsultar o pagamento pela API |

## 3. Escopo

**Dentro:** catálogo de planos (preços + recursos + limites) em código ou banco; clientes ligados a uma conta ou
tenant; assinaturas mensais e anuais, teste grátis, troca com proporcional e prévia, cancelamento no fim ou
imediato, retomada; uso medido idempotente; cobranças avulsas; cupons; créditos; faturas com numeração;
cobrança automática e dunning; limite de gasto; entitlements (`billing.Require("feature")`, limites); provedores
manual (PIX/boleto/transferência), Stripe, Asaas e Mercado Pago; rotas do cliente e do admin; webhooks dos
provedores verificados e idempotentes; eventos para notify/webhooks.

**Fora:** emissão de NF-e/NFS-e (gancho `OnInvoiceFinalized` para o app integrar com o emissor), cálculo de
impostos, contabilidade/reconhecimento de receita, câmbio automático, dados de cartão no app (sempre página do
provedor: fora do escopo PCI), PDF de fatura (HTML renderizável; PDF pode vir depois).

## 4. Arquitetura

```
billing/                       github.com/rodrigocelsius/go-nitro/billing/v2
  domain/                      regras puras: valores, proporcional, fatura, cupom, crédito, dunning (porte do pgharbor)
  billing.go                   New, Config, Plans (catálogo), Hooks
  service_*.go                 clientes, assinaturas, uso, faturas, rodada de cobrança
  entitlements.go              Require/Limit/Usage, middlewares
  http.go, admin.go, hooks.go  Mount, MountAdmin, rotas de webhook dos provedores
  provider.go                  interface Provider
  manual/ stripe/ asaas/ mercadopago/    provedores (só net/http)
  memstore.go, store.go
  billingtest/                 relógio, provedor falso, StoreSuite
billing/sqlstore/              submódulo: BLinq + migrations (prefixo bil_)
```

- **Dono:** `Customer.OwnerID` = tenant (apps multi-tenant) ou conta (apps B2C), escolhido em `Config.Owner`.
- **Rodada:** laço periódico (`scheduler`) fecha períodos vencidos, emite faturas, cobra as devidas e aplica o
  dunning; protegido por lease para rodar em uma réplica por vez; `RunRound` manual para testes/admin.
- **Eventos:** gravados com o dado (outbox interno) e entregues a `Hooks.OnEvent` depois do commit; o `nitrogen
  install billing` liga ao notify (e-mails) e aos webhooks (eventos para o cliente) quando instalados.

### Tabelas (prefixo padrão `bil_`)

`bil_customers`, `bil_prices`, `bil_plans` (opcional, quando o catálogo vem do banco), `bil_subscriptions`,
`bil_subscription_items`, `bil_usage` (chave única), `bil_charges`, `bil_coupons`, `bil_redemptions`,
`bil_credits`, `bil_invoices`, `bil_invoice_lines`, `bil_payments` (tentativas), `bil_provider_events` (ids de
webhook processados), `bil_events` (outbox), `bil_locks` (lease da rodada).

## 5. Especificação

### 5.1 Catálogo

```go
var Plans = billing.Define(
    billing.Plan("free", billing.Features("projects"), billing.Limits{"projects": 3, "members": 1}),
    billing.Plan("pro",
        billing.Monthly("BRL", 49_00), billing.Yearly("BRL", 490_00), billing.Trial(14*24*time.Hour),
        billing.Features("projects", "api", "sso"), billing.Limits{"projects": 50, "members": 10},
        billing.Metered("api_calls", billing.PerUnit("BRL", 1_000), billing.Included(100_000)), // R$ 0,001 por chamada
    ),
)
```

- Valores em unidades menores (`int64`); preço unitário de medidor em milionésimos (frações de centavo exatas,
  como no pgharbor); quantidades em milésimos (`int64`), nunca `float64`.
- Mudar preço cria versão nova; assinaturas antigas mantêm a sua até trocar (regra do pgharbor).
- Validação no boot: moeda ISO 4217, valores ≥ 0, limites e recursos declarados, plano padrão existente.

### 5.2 Entitlements

```go
api.Post("/projects", h.Create, billing.Require("projects"), billing.Within("projects", countProjects))
api.Get("/reports", h.Reports, billing.RequireActive()) // past_due passa no período de graça; suspended → 402
```

`402 PAYMENT_REQUIRED` (suspenso), `403 PLAN_UPGRADE_REQUIRED` (recurso fora do plano) e `403 PLAN_LIMIT_REACHED`
(limite), com o plano que libera no corpo. `billing.Of(c)` devolve plano, status e limites do dono (cache curto,
invalidado em mudança de assinatura).

### 5.3 Provedores

```go
type Provider interface {
    Name() string
    EnsureCustomer(ctx, Customer) (providerID string, err error)
    SetupURL(ctx, Customer, successURL, cancelURL string) (string, error)       // página do provedor para salvar o meio de pagamento
    Charge(ctx, Customer, Invoice, attempt int) (ChargeResult, error)          // idempotente por fatura × tentativa
    PaymentURL(ctx, Customer, Invoice) (string, error)                         // PIX/boleto/checkout da fatura
    Webhook(ctx, WebhookRequest) (WebhookEvent, error)                         // verifica e lê; WebhookRequest = cabeçalhos, query, corpo cru
    Refund(ctx, Payment, amount int64) error
}
```

| Provedor | Pagamento | Verificação do webhook |
|----------|-----------|------------------------|
| `manual` | transferência, PIX, boleto marcados pelo operador; `+pay`/`+fail` em desenvolvimento | HMAC-SHA256 do corpo (`X-Billing-Signature`) |
| `stripe` | cartão salvo pelo Checkout (`setup`), PaymentIntent fora da sessão, Customer Portal | `Stripe-Signature` (t + v1, tolerância 5 min) |
| `asaas` | PIX (QR/copia e cola), boleto, cartão; cobrança por fatura | `asaas-access-token` em tempo constante **e** reconsulta da cobrança pela API |
| `mercadopago` | PIX, boleto, cartão (Checkout Pro) | `x-signature` (HMAC de `id`, `request-id`, `ts`) **e** reconsulta do pagamento pela API |

Regra geral: o webhook só informa "algo mudou"; o estado (pago, valor, moeda) é confirmado pela API do provedor
quando a verificação do provedor é fraca, e o valor recebido tem que bater com o da fatura.

### 5.4 Rotas

Cliente (montadas em `/billing`, dono do token; `billing.read` / `billing.manage`):

| Rota | Ação |
|------|------|
| `GET /` | plano, status, período, uso do período, próxima fatura (prévia) |
| `GET /plans` | catálogo público com preços |
| `POST /subscription {"plan", "interval", "coupon"}` · `?preview=true` | assinar/trocar (prévia do proporcional) |
| `POST /subscription/cancel {"at_period_end"}` · `/resume` | cancelar, retomar |
| `POST /payment-method` | URL de setup do provedor |
| `GET /invoices` · `GET /invoices/:id` · `POST /invoices/:id/pay` | faturas, detalhe (HTML), link de pagamento (PIX/boleto) |
| `GET /usage?meter=` | uso por medidor no período |

Admin (`MountAdmin`, `billing.admin`): clientes, preços/planos (quando no banco), cupons, créditos, cobranças
avulsas, `invoice-now`, marcar paga, anular, reembolsar, limite de gasto, rodar a rodada.

Provedores (públicas, sem sessão): `POST /billing/webhooks/:provider` — corpo cru limitado, verificação,
idempotência por id do evento (`bil_provider_events`), resposta 2xx rápida.

Uso medido pelo app: `b.RecordUsage(ctx, owner, "api_calls", qty, billing.Key(k))` (sem rota pública).

### 5.5 Eventos

`invoice.finalized`, `invoice.paid`, `invoice.payment_failed` (`final`), `invoice.voided`, `customer.status_changed`,
`customer.spend_limit_reached`, `subscription.created`, `subscription.changed`, `subscription.canceled`,
`subscription.trial_will_end` (3 dias antes), `payment.refunded`.

## 6. Segurança

| Ameaça | Defesa |
|--------|--------|
| Webhook falso marcando fatura como paga | Verificação por provedor + reconsulta pela API (Asaas, Mercado Pago) + valor e moeda batendo com a fatura |
| Replay de webhook | Id do evento único em `bil_provider_events`; tolerância de timestamp onde houver |
| Cobrança dupla | Chave de idempotência do provedor por fatura × tentativa; transição de status por UPDATE condicional; teste com rodadas concorrentes |
| Valor manipulado pelo cliente | Preço sempre do catálogo no servidor; o cliente só escolhe plano/intervalo |
| IDOR em faturas/assinatura | Dono vem do token (tenant/conta), nunca do corpo; matriz de testes |
| Brute force de cupom | Códigos com entropia, limite de tentativas por dono, limite de usos com UPDATE condicional |
| Overflow/arredondamento | `int64` em unidades menores, checagem de overflow, testes de propriedade (soma das linhas = total, proporcional nunca negativo) |
| Uso negativo ou inflado | Quantidade validada (> 0, teto por relatório), chave idempotente |
| Vazamento de segredos de provedor | Só em env/config; nunca em logs; selados se guardados por tenant |
| PCI | Nenhum dado de cartão passa pelo app (páginas hospedadas) |
| Escalada via admin | `billing.admin` separado; ações de dinheiro (reembolso, crédito, marcar paga) em auditoria e com sudo (identity) |

## 7. DX

```bash
nitrogen install billing      # env do provedor, store SQL, catálogo de exemplo, Mount + rodada, ligações com notify/webhooks
```

```go
b, _ := billing.New(cfg.Billing, billing.WithStore(sqlstore.New(db)), billing.WithPlans(Plans),
    billing.WithProvider(asaas.New(cfg.Asaas)))
b.Mount(app, "/billing"); b.MountAdmin(app, "/admin/billing")
go b.Start(ctx) // rodada periódica
```

## 8. Fases

| Fase | Entregas |
|------|----------|
| [B0](B0-preparacao.md) | Módulo, ADR, contratos, plano de porte do pgharbor |
| [B1](B1-dominio.md) | Domínio puro portado (valores, proporcional, fatura, cupom, crédito, dunning) com testes de propriedade |
| [B2](B2-servico.md) | Catálogo, clientes, assinaturas, uso, faturas, rodada, eventos, store em memória |
| [B3](B3-provedores.md) | Interface de provedor, manual e Stripe; webhooks verificados e idempotentes |
| [B4](B4-http-entitlements.md) | Rotas do cliente e do admin, entitlements, `sqlstore` |
| [B5](B5-provedores-br.md) | Asaas e Mercado Pago (PIX, boleto, cartão) |
| [B6](B6-cli-docs-seguranca.md) | CLI, exemplo, guias, testes de segurança do módulo |

## 9. Testes

- Portar os testes de domínio e o fluxo de integração do pgharbor (Postgres real).
- Testes de propriedade (fuzz) para fatura e proporcional.
- Relógio falso para períodos, teste grátis, dunning e validade de créditos.
- Provedores contra servidores falsos; Stripe também contra `stripe-mock` (`STRIPE_MOCK_URL`); vetores de
  assinatura de cada provedor.
- Concorrência: duas rodadas em paralelo não emitem fatura nem cobram duas vezes; resgates simultâneos de cupom
  respeitam o limite.

## 10. Riscos

| Risco | Mitigação |
|-------|-----------|
| Regras fiscais brasileiras (NF-e) | Fora do escopo; gancho e documentação |
| APIs dos provedores mudam | Pacotes isolados, testes de contrato com servidor falso, versão de API fixada |
| Complexidade de proporcional/anual | Domínio puro com testes de propriedade antes do serviço |
| Rodada em várias réplicas | Lease em `bil_locks`; idempotência como segunda barreira |

## Fontes

- Laravel Cashier: <https://laravel.com/docs/billing>
- Stripe Billing e webhooks em Go: <https://docs.stripe.com/billing/quickstart>, <https://docs.stripe.com/webhooks?lang=go>
- billow (Go): <https://pkg.go.dev/github.com/nulllvoid/billow>
- Lago: <https://github.com/getlago/lago>; Kill Bill vs Lago: <https://ossalt.com/compare/kill-bill-vs-lago>
- Asaas, webhooks: <https://docs.asaas.com/docs/about-webhooks>; guia Hookdeck: <https://hookdeck.com/webhooks/platforms/guide-to-asaas-webhooks-features-and-best-practices>
- Mercado Pago, notificações: <https://www.mercadopago.com.br/developers/en/docs/checkout-pro-orders/notifications>
- `../Prod/pgharbor/modules/billing`, `../Prod/pulse/pulse-admin/backend/internal/domain/billing`, `../Prod/fluxbase/services/go/domains/internal/adapter/stripe`
