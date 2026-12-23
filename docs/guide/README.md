# Guides

**Language:** [English](README.md) · [Português](../pt/guide/README.md)

Human docs for Nitro. For agents: [PLAYBOOK (EN)](../ai/PLAYBOOK.en.md) · [Playbook (PT)](../ai/PLAYBOOK.md) · [`../../AGENTS.md`](../../AGENTS.md).

## Getting started

| Guide | Contents |
|------|----------|
| [Welcome](welcome.md) | Install and hello world |
| [philosophy](philosophy.md) | The rules behind the API |
| [architecture](architecture.md) | Layers, modules and the dependency rule |
| [migration to v3](migration-v3.md) | From v2, with `nitrogen upgrade` |
| [Cache](cache.md) | L1/L2 resource cache, replicas, tenants |
| [Production](production.md) | Checklist: what to set, what is verified |
| [Performance](performance.md) | Costs and tuning |
| [Typed handlers](typed-handlers.md) | `nitro.Handle`, deprecation, Problem Details |
| [Conventions](conventions.md) | CoC contract: defaults, tenant, IP |

## HTTP

| Guide | Contents |
|------|----------|
| [Routing](routing.md) | Routes, groups, Mount, Static/SPA, Hooks, reverse URL |
| [Request](request.md) | Path, query, CT-aware body, form |
| [Responses](responses.md) | OK, Created, File, Stream… |
| [Errors](errors.md) | Errors and status codes |
| [Context](context.md) | Ctx cheatsheet |
| [Middleware](middleware.md) | Defaults and opt-in |
| [Recipes](recipes.md) | Pagination, upload, SSE, WS, Resource |
| [Business Resource](business-resource.md) | Commands, Queries, Rules on `ResourceConfig` |
| [Resource security](resource-security.md) | Authentication, ownership, tenant, RLS |
| [Resource hooks](resource-hooks.md) | `AfterCreate`, `BeforeUpdate`, … |
| [Transactions](transactions.md) | Ambient `InTx`, atomic Resource hooks, `AfterCommit`, retries |

## Domain

| Guide | Contents |
|------|----------|
| [Model field tags](models.md) | Optional `json`/`db` tags, default snake_case naming |
| [Validation](validation.md) | Tags, Parse, registry, BR plugin |
| [Config (env)](config.md) | Nested `ConfigOf`, CSV, aliases |
| [Identity](identity.md) | `identity`: accounts, sessions, MFA, roles — the default for apps with users |
| [Authentication](authentication.md) | JWT, sessions, OAuth2 |
| [Authorization](authorization.md) | `identity/authz`: permissions, roles per tenant, policies, `ResourceGuard` |
| [Webhooks](webhooks.md) | `webhooks`: outgoing (outbox, retries, signatures, management API) and inbound verification |
| [Notifications](notify.md) | `notify`: e-mail, in-app feed with SSE, chat, SMS, WhatsApp and push; templates, preferences, digests |
| [Billing](billing.md) | `billing`: plans, subscriptions, metered usage, invoices, dunning, entitlements; manual, Stripe, Asaas and Mercado Pago |
| [BFF](bff.md) | Backend-for-frontend |
| [Data layer](data-layer.md) | **BLinq default**: Store, Gateway, Resource |
| [BLinq](blinq.md) | Typed DSL (`modelgen`), migrate, codegen — **default with Postgres** |

## Ops

| Guide | Contents |
|------|----------|
| [CLI (nitrogen)](cli.md) | `new`, `install`, `make:*`, `migrate`, doctor |
| [Messaging](messaging.md) | In-memory / Postgres / RabbitMQ / NATS / Kafka queue, workers, fleet, resilience |
| [Storage](storage.md) | Object storage: local disk with signed links, or S3-compatible |
| [Testing](testing.md) | TestClient |
| [Deployment](deployment.md) | Deploy |
| [Benchmarks](../extra/benchmarks.md) | Current numbers |

> HTTP/DB/auth guides live in `docs/guide/` (this index).
