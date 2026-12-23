# Guides

**Idioma:** [Português](README.md) · [English](../../guide/README.md)

Documentação humana do Nitro. Para agentes: [playbook](../../ai/PLAYBOOK.md) · [`../../../AGENTS.md`](../../../AGENTS.md) · [`../../../CLAUDE.md`](../../../CLAUDE.md) · [`../../../AI.md`](../../../AI.md).

Validação (EN + PT): [English](../../guide/validation.md) · [Português](validation.md).

## Começar

| Guia | Conteúdo |
|------|----------|
| [Welcome](welcome.md) | Instalação e hello world |
| [filosofia](philosophy.md) | As regras por trás da API |
| [arquitetura](architecture.md) | Camadas, módulos e a regra de dependência |
| [migração para a v3](migration-v3.md) | Vindo da v2, com `nitrogen upgrade` |
| [convenções](conventions.md) | Todos os padrões e como trocá-los |
| [produção](production.md) | O que definir e o que já foi verificado |

## HTTP

| Guia | Conteúdo |
|------|----------|
| [Routing](routing.md) | Rotas, grupos, Mount, Static/SPA, Hooks, reverse URL |
| [Request](request.md) | Path, query, body CT-aware, form |
| [Responses](responses.md) | OK, Created, File, Stream… |
| [Errors](errors.md) | Erros e status |
| [Context](context.md) | Cheatsheet do Ctx |
| [Middleware](middleware.md) | Defaults e opt-in |
| [Handlers tipados](typed-handlers.md) | `nitro.Handle`, depreciação, Problem Details |
| [Desempenho](performance.md) | Custos e ajustes |
| [Recipes](recipes.md) | Paginação, upload, SSE, WS, Resource |

## Domínio

| Guia | Conteúdo |
|------|----------|
| [Validation](validation.md) | Tags, Parse, registry ([EN](../../guide/validation.md) · [PT](validation.md)) |
| [Config (env)](config.md) | `ConfigOf` nested, CSV, aliases |
| [Identity](identity.md) | `identity`: contas, sessões, MFA, papéis — o padrão para apps com usuários |
| [Authentication](authentication.md) | JWT, sessions, OAuth2 |
| [Autorização](authorization.md) | `identity/authz`: permissões, papéis por tenant, políticas, `ResourceGuard` |
| [Webhooks](webhooks.md) | `webhooks`: saída (outbox, novas tentativas, assinaturas, API de gestão) e verificação de entrada |
| [Notificações](notify.md) | `notify`: e-mail, feed no app com SSE, chat, SMS, WhatsApp e push; templates, preferências, resumos |
| [Cobrança](billing.md) | `billing`: planos, assinaturas, uso medido, faturas, dunning, entitlements; manual, Stripe, Asaas e Mercado Pago |
| [BFF](bff.md) | Backend-for-frontend |
| [Data layer](data-layer.md) | **Padrão BLinq**: Store, Gateway, Resource |
| [Regras no Resource](business-resource.md) | Commands, Queries, Rules, dono, itens |
| [Hooks do Resource](resource-hooks.md) | `BeforeWrite`, `AfterCreate`, hooks tipados |
| [Segurança do Resource](resource-security.md) | Autenticação, dono, tenant, RLS |
| [Models](models.md) | Tags opcionais e campos protegidos |
| [Cache](cache.md) | Por processo ou compartilhado |
| [Transações](transactions.md) | `InTx` ambiente, hooks atômicos no Resource, `AfterCommit`, retentativas |
| [BLinq](blinq.md) | DSL tipada (`modelgen`), migrate, codegen — **padrão com Postgres** |

## Ops

| Guia | Conteúdo |
|------|----------|
| [CLI (nitrogen)](cli.md) | `new`, `install`, `make:*`, `migrate`, doctor |
| [Messaging](messaging.md) | Fila em memória / Postgres / RabbitMQ / NATS / Kafka, workers, fleet, resilience |
| [Armazenamento](storage.md) | Objetos: disco local com links assinados, ou compatível com S3 |
| [Testing](testing.md) | TestClient |
| [Deployment](deployment.md) | Deploy |
| [Benchmarks](../extra/benchmarks.md) | Números atuais |

> A cópia canônica em inglês fica em `docs/guide/`. Este índice é a versão em português.
