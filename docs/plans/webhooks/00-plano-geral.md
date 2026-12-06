# Plano: módulo `webhooks` — webhooks de saída e verificação de entrada

> Módulo opcional `github.com/rodrigocelsius/go-nitro/webhooks/v2`: o app publica eventos (`invoice.paid`,
> `order.created`) e o módulo os entrega, assinados no padrão [Standard Webhooks](https://github.com/standard-webhooks/standard-webhooks),
> aos endpoints que cada cliente (tenant) cadastrou, com retry, histórico, reenvio e proteção contra SSRF.
> Inclui a verificação de webhooks recebidos (Standard Webhooks, HMAC genérico, anti-replay).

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

**No go-nitro:** nada de webhooks de saída. `queue/` (fila com fallback em memória e adaptadores AMQP/NATS/Kafka) e
`scheduler/` (cron/intervalo) servem de apoio, mas não guardam histórico de entrega por destino. O `identity`
já tem os padrões a reaproveitar: AES-GCM com chave derivada (HKDF) para segredos em repouso, UPDATE condicional
no store para concorrência entre réplicas, eventos depois do commit.

**Em `../Prod`:**

- `webhook/webhook_saas` — plano e implementação de um SaaS de webhooks (gateway Go Nitro + ingest/delivery em
  Rust). Aproveitar: o diagnóstico do webhook antigo do Keyzen (assinatura `SHA256(payload||secret)` sem HMAC,
  sem `webhook-id`, claim sem `SKIP LOCKED` → entrega dupla, segredo em texto puro na API, IDOR no update de
  endpoint) vira a lista de erros a não repetir; o modelo `applications/endpoints/messages/attempts` e a decisão
  por Standard Webhooks com dupla assinatura na rotação de segredo.
- `pgharbor/modules/billing` — recebe webhooks (Stripe com assinatura, provedor manual com
  `X-Billing-Signature` = HMAC-SHA256 hex do corpo) e publica eventos por outbox transacional. Aproveitar o
  outbox (evento gravado na mesma transação do dado).
- `notification_saas` — usa o mesmo padrão de entrega (fila, attempts, DLQ) para canais de notificação: o motor
  de entrega deste módulo é a base do `notify`.

## 2. Referências e concorrentes

| Referência | O que tem | O que levar |
|------------|-----------|-------------|
| Svix (SaaS; servidor em Rust, libs Go) | Standard Webhooks, schedule de retry publicado (imediato, 5 s, 5 min, 30 min, 2 h, 5 h, 10 h, 10 h), portal do consumidor, replay, desativação automática | Schedule e semântica: só 2xx é sucesso, timeout de 15 s, jitter, replay desde uma data |
| Convoy (Go, open source) | Gateway de webhooks de entrada e saída, bloqueio de IPs internos, allowlist de CIDR, recomenda proxy de saída (smokescreen) | Bloqueio de IP no dial + opção de proxy de saída |
| Standard Webhooks (spec, lib Go de referência) | Cabeçalhos `webhook-id`, `webhook-timestamp`, `webhook-signature` (`v1,<base64>` HMAC-SHA256 de `id.timestamp.body`; `v1a` Ed25519), segredo `whsec_`, várias assinaturas separadas por espaço | Implementar o formato e passar nos vetores da spec |
| Hookdeck (guias) | 429 respeita `Retry-After`; 410 Gone para de tentar; 3xx é falha (não seguir redirecionamento) | Regras de resposta |
| doyensec/safeurl, `code.dny.dev/ssrf`, artigo de A. Ayer | Verificação do IP resolvido no `net.Dialer.Control` (pega DNS rebinding), faixas IPv4/IPv6 completas; CVE-2026-54452 (faixas NAT64/IPv6 esquecidas) | Classificador próprio com a lista completa e teste para cada faixa |
| Laravel (spatie/laravel-webhook-server), Rails | Job por chamada, assinatura HMAC, backoff | DX simples: `Publish` numa linha |
| OWASP Webhook Security Cheat Sheet | HTTPS, assinatura com timestamp, anti-replay, SSRF | Checklist da fase de segurança |

Bibliotecas Go encontradas (`krofort/std-webhooks-go`, `faustbrian/go-webhook`, Hookbound, `aatuh/api-toolkit`)
cobrem só assinatura ou entrega simples; nenhuma traz store, histórico, portal e multi-tenant integrados a um
framework. A spec é pequena: implementação própria sem dependência, validada pelos vetores oficiais.

## 3. Escopo

**Dentro:** catálogo de tipos de evento; endpoints por tenant (URL, filtros de tipo, segredo, status); publicação
transacional com chave de idempotência; fan-out para os endpoints; entrega com retry, jitter, `Retry-After`, 410,
circuit breaker por endpoint, desativação automática; histórico de tentativas; reenvio e recuperação desde uma
data; rotação de segredo com dupla assinatura; evento de teste; API de gestão por tenant; verificação de entrada.

**Fora (por ora):** UI de portal (só API; o app faz a tela), transformação de payload por script, fan-in/roteamento
de webhooks de entrada para destinos (gateway estilo Hookdeck), mTLS de saída (fica como opção de `http.Client`).

## 4. Arquitetura

```
webhooks/                      github.com/rodrigocelsius/go-nitro/webhooks/v2
  webhooks.go                  New, Config, Options, Catalog (Define/Event)
  publish.go                   Publish (outbox, idempotência, fan-out)
  dispatcher.go                workers, lease, retry, circuit breaker
  http.go, admin.go            Mount (API de gestão por tenant)
  receive.go                   middleware de entrada (Standard Webhooks, HMAC, anti-replay)
  memstore.go, store.go        Store (contrato) + memória
  signature/                   Sign/Verify Standard Webhooks (HMAC v1, Ed25519 v1a), sem dependências
  safehttp/                    cliente HTTP anti-SSRF (reusado por notify e billing)
  webhookstest/                fake de endpoint, relógio, StoreSuite
webhooks/sqlstore/             submódulo: BLinq + migrations (prefixo padrão wh_)
```

Fluxo:

1. `wh.Publish(ctx, tenantID, "invoice.paid", payload, webhooks.Key(k))` dentro da transação do app grava a
   mensagem e uma entrega por endpoint inscrito (fan-out na publicação). Sem transação, grava sozinha.
2. O `Dispatcher` (iniciado por `wh.Start(ctx)`, N workers) reserva entregas vencidas com *lease* por UPDATE
   condicional (`status=pending AND next_at<=now AND (lease_until IS NULL OR lease_until<now)`), assina, envia e
   grava a tentativa.
3. Sucesso fecha a entrega; falha agenda a próxima conforme o schedule; esgotado, `failed` (reenviável).
4. Endpoint falhando sem parar por `DisableAfter` (5 dias) é desativado e gera `endpoint.disabled` (ganchos →
   notify avisa o tenant).

### Tabelas (prefixo configurável, padrão `wh_`)

| Tabela | Colunas principais |
|--------|-------------------|
| `wh_endpoints` | id, tenant_id, url, description, event_types (vazio = todos), secret (selado), prev_secret (selado) + prev_until, status (`active`/`disabled`), disabled_reason, failing_since, rate_limit, created_at, updated_at |
| `wh_messages` | id (`msg_…`), tenant_id, event_type, payload (JSON), idempotency_key (único por tenant), created_at |
| `wh_deliveries` | id, message_id, endpoint_id, status (`pending`/`succeeded`/`failed`), attempts, next_at, lease_until, lease_owner, last_status, updated_at |
| `wh_attempts` | id, delivery_id, at, status_code, latency_ms, response (4 KB), error |

Retenção: mensagens e tentativas expiram depois de `Retention` (30 dias), apagadas pelo laço de manutenção.

## 5. Especificação

### 5.1 Catálogo

```go
var Events = webhooks.Define(
    webhooks.Event("invoice.paid", "An invoice was paid", Invoice{}),     // schema de exemplo para docs/OpenAPI
    webhooks.Event("order.created", "An order was created", Order{}),
)
```

`Publish` de tipo não declarado é erro (como `authz`). Endpoint pode filtrar tipos; tipo desconhecido no filtro é
recusado no cadastro.

### 5.2 Entrega

- Cabeçalhos: `webhook-id` (id da mensagem, estável entre tentativas), `webhook-timestamp` (de cada tentativa),
  `webhook-signature` (`v1,<base64>` por segredo ativo), `Content-Type: application/json`, `User-Agent:
  nitro-webhooks/<versão>`.
- Corpo: `{"type", "timestamp", "data"}` (formato da spec).
- Sucesso: 2xx. Falha: o resto, timeout (15 s), erro de rede. 3xx não é seguido. 410: desativa o endpoint.
  429/503 com `Retry-After`: respeita (limitado ao maior passo do schedule).
- Schedule padrão (configurável): imediato, 5 s, 5 min, 30 min, 2 h, 5 h, 10 h, 10 h, com jitter de ±20 %.
- Circuit breaker por endpoint: depois de 5 falhas seguidas, as entregas novas do endpoint esperam a próxima janela
  em vez de bater nele em paralelo.
- Ordem não garantida (como Svix); o consumidor usa `webhook-id` para idempotência.
- Corpo máximo 256 KB (configurável); resposta lida até 4 KB.

### 5.3 Segredos

- `whsec_` + base64 de 24 bytes aleatórios; mostrado só na criação e na rotação; guardado selado (AES-256-GCM,
  chave HKDF de `WEBHOOKS_SECRET`, id do endpoint como dado associado).
- Rotação: o segredo antigo continua assinando por 24 h (duas assinaturas no cabeçalho).
- Opcional (W4): assinatura assimétrica Ed25519 (`v1a`), chave pública publicável.

### 5.4 API de gestão (montada em `/webhooks`, por tenant)

| Rota | Permissão |
|------|-----------|
| `GET /event-types` | `webhooks.read` |
| `GET` · `POST /endpoints` | `webhooks.read` · `webhooks.manage` |
| `GET` · `PATCH` · `DELETE /endpoints/:id` | idem |
| `POST /endpoints/:id/rotate-secret` · `/enable` · `/test` | `webhooks.manage` |
| `POST /endpoints/:id/recover {"since"}` | `webhooks.manage` (reenvia as falhas desde a data) |
| `GET /messages?event_type=&since=` · `GET /messages/:id` | `webhooks.read` |
| `GET /messages/:id/attempts` · `POST /messages/:id/resend` | `webhooks.read` · `webhooks.manage` |

O tenant vem do `authz.Subject`; endpoint de outro tenant responde 404. Sem `identity`, `Mount` aceita uma função
`TenantOf(c)`.

### 5.5 Entrada

```go
app.Post("/hooks/github", h, webhooks.VerifyHMAC("X-Hub-Signature-256", "sha256=", secret))
app.Post("/hooks/partner", h, webhooks.VerifyStandard(secret, webhooks.Tolerance(5*time.Minute)))
```

Lê o corpo cru, compara em tempo constante, recusa timestamp fora da tolerância, guarda `webhook-id` visto
(memória ou store, TTL = tolerância × 2) e responde 409 a repetidos. `signature.Verify` funciona sem o resto do
módulo (para quem só recebe).

### 5.6 Eventos e ganchos

`Hooks.OnEvent`: `endpoint.created`, `endpoint.disabled` (motivo), `endpoint.enabled`, `message.failed`
(esgotou), `secret.rotated`. Métricas OTEL: tentativas por resultado, latência, atraso da fila, entregas
pendentes.

## 6. Segurança

| Ameaça | Defesa |
|--------|--------|
| SSRF (endpoint apontando para rede interna, metadados da nuvem) | `safehttp`: verificação do IP **resolvido** no `Dialer.Control`, a cada tentativa; bloqueia loopback, RFC 1918, link-local (169.254/16, fe80::/10), CGNAT 100.64/10, 0.0.0.0/8, multicast, broadcast, ULA fc00::/7, IPv4 mapeado, NAT64 (64:ff9b::/96, 64:ff9b:1::/48), 6to4/Teredo, faixas de documentação; HTTPS obrigatório fora de desenvolvimento; sem redirecionamentos; `AllowPrivate` só para testes; proxy de saída opcional |
| Falsificação/replay de entrega | HMAC sobre `id.timestamp.body`, timestamp por tentativa, verificação com tolerância e memória de ids |
| Vazamento de segredo | Selado em repouso, mostrado só uma vez, nunca em logs; rotação com janela |
| IDOR entre tenants | Toda consulta filtra por tenant; teste de matriz rota × tenant |
| Entrega dupla entre réplicas | Lease por UPDATE condicional; teste com N workers concorrentes |
| DoS pelo destino (lento, resposta enorme) | Timeout, leitura limitada, concorrência por endpoint, circuit breaker |
| DoS pelo publicador (payload enorme, fan-out) | Limite de corpo, limite de endpoints por tenant (padrão 20), limite de taxa de publicação opcional |
| Injeção em cabeçalhos | Cabeçalhos fixos; descrição e URL validadas (sem CR/LF, `url.Parse` estrito, sem userinfo) |

## 7. DX

```bash
nitrogen install webhooks     # env WEBHOOKS_SECRET, store SQL se houver banco, catálogo de exemplo, Mount + Start
```

```go
wh, _ := webhooks.New(cfg.Webhooks, webhooks.WithStore(sqlstore.New(db)), webhooks.WithCatalog(Events))
wh.Mount(app, "/webhooks")   // API de gestão por tenant (authz)
go wh.Start(ctx)              // dispatcher

// num caso de uso, na mesma transação da regra de negócio
err := wh.Publish(ctx, tenantID, "order.created", order, webhooks.Key(order.ID.String()))
```

## 8. Fases

| Fase | Entregas |
|------|----------|
| [W0](W0-preparacao.md) | Módulo, ADR, catálogo e contratos, plano aprovado |
| [W1](W1-nucleo.md) | `signature`, `safehttp`, Publish, dispatcher, store em memória, schedule, testes |
| [W2](W2-persistencia.md) | `sqlstore` (Postgres/SQLite), lease entre réplicas, retenção, segredos selados, rotação, desativação automática, OTEL |
| [W3](W3-api-entrada.md) | API de gestão (`Mount`, authz, tenant), reenvio/recuperação, evento de teste, verificação de entrada |
| [W4](W4-cli-docs-seguranca.md) | `nitrogen install webhooks`, exemplo, guias en + pt, Ed25519, testes de segurança do módulo |

## 9. Testes

- Vetores oficiais da spec Standard Webhooks (assinar e verificar).
- Servidor HTTP falso com respostas programáveis (2xx, 4xx, 410, 429 com `Retry-After`, lento, resposta enorme,
  redirect).
- Relógio falso para o schedule; teste de jitter dentro da faixa.
- Concorrência: 8 dispatchers sobre o mesmo store, 1 000 entregas, cada uma exatamente uma vez com sucesso.
- `StoreSuite` para memória, SQLite e Postgres (`NITRO_TEST_POSTGRES_URL`).
- SSRF: tabela com cada faixa bloqueada (IPv4/IPv6/mapeado/NAT64), resolvedor falso para DNS rebinding,
  redirect para IP interno.
- Fuzz: verificação de assinatura, parsing de cabeçalhos, classificador de IP.

## 10. Riscos

| Risco | Mitigação |
|-------|-----------|
| Volume alto saturando o banco do app | Retenção, índices de reserva, opção de store separado; documentar limites e quando usar Svix/Convoy |
| Classificador de IP incompleto (novas faixas) | Lista central testada, atualização acompanhada de advisories (ex.: CVE-2026-54452) |
| Proxy de saída anula a verificação no dial | Documentar: com proxy, o filtro vai para o proxy (smokescreen) |

## Fontes

- Standard Webhooks: <https://github.com/standard-webhooks/standard-webhooks>
- Svix, retries: <https://docs.svix.com/retries>, <https://www.svix.com/resources/webhook-best-practices/retries/>
- Hookdeck, retry best practices: <https://hookdeck.com/docs/outpost/guides/outbound-webhook-retry-best-practices>
- Convoy, SSRF: <https://getconvoy.io/docs/webhook-guides/tackling-ssrf>
- doyensec/safeurl: <https://github.com/doyensec/safeurl>; advisory GO-2026-5997 / CVE-2026-54452: <https://osv.dev/vulnerability/GO-2026-5997>
- A. Ayer, Preventing SSRF in Go: <https://www.agwa.name/blog/post/preventing_server_side_request_forgery_in_golang>
- OWASP Webhook Security Cheat Sheet: <https://cheatsheetseries.owasp.org/cheatsheets/Webhook_Security_Cheat_Sheet.html>
- `../Prod/webhook/webhook_saas/webhook_saas.md`, `../Prod/pgharbor/modules/billing`
