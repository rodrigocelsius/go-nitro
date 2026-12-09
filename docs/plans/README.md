# Planos de desenvolvimento

Módulos opcionais do go-nitro, cada um com o próprio `go.mod`, separados do núcleo (`pkg/`, `domain/`,
`usecases/`), como o `identity`. O app instala só o que usa (`nitrogen install <módulo>`).

| Ordem | Plano | Módulo | Status |
|-------|-------|--------|--------|
| 1 | [`identity/`](identity/README.md) — contas, sessões, MFA, autorização | `identity/v2` | F0–F6 ✅ · F7 ⏳ (tags v2.4.0 aguardam confirmação) |
| 2 | [`webhooks/`](webhooks/README.md) — webhooks de saída assinados e verificação de entrada | `webhooks/v2` | W0–W4 ✅ |
| 3 | [`notify/`](notify/README.md) — notificações multicanal (e-mail, in-app, chat, SMS, push) | `notify/v2` | N0–N1 ✅ · N2 em andamento · N3–N5 pendentes |
| 4 | [`billing/`](billing/README.md) — planos, assinaturas, uso medido, faturas, cobrança | `billing/v2` | ⬜ pendente |
| 5 | [`seguranca/`](seguranca/README.md) — testes de segurança extensivos dos quatro módulos | — | ⬜ pendente |
| 6 | Release dos módulos novos (`v2.5.0`), mesmo roteiro do [`identity/F7`](identity/F7-release.md) | — | ⬜ pendente |

## Decisões de ordem e integração (2026-12-06)

| # | Decisão | Motivo |
|---|---------|--------|
| P1 | Execução: identity F6 → F7 → webhooks → notify → billing → segurança → release. | Pedido do usuário: terminar o auth antes. Entre os três novos, a ordem segue a dependência técnica: o billing publica eventos (webhooks) e avisa clientes (notify); o notify usa o cliente HTTP anti-SSRF e o motor de entrega dos webhooks. |
| P2 | Os módulos **não importam uns aos outros**, exceto `notify` → `webhooks/safehttp` (cliente HTTP anti-SSRF). A ligação (eventos do billing viram webhooks e notificações; e-mails do identity passam pelo notify) é feita por ganchos `OnEvent` e gerada pelo `nitrogen install`. | Cada módulo continua útil sozinho e a dependência não vaza. |
| P3 | Mesmo padrão do identity: catálogo em código validado no boot, store em memória por padrão e `sqlstore` (BLinq, Postgres/SQLite) em submódulo, migrations próprias com prefixo de tabela, `*test` com fakes, rotas montadas com `Mount` e protegidas por `identity/authz`, eventos depois do commit, OTEL, guias en + pt. | Consistência e DX já validadas no identity. |
| P4 | Entrega assíncrona durável sem broker obrigatório: linhas de entrega no próprio store, reservadas com *lease* por UPDATE condicional (funciona em Postgres e SQLite, várias réplicas). Fila externa (NATS/Kafka do `queue/`) fica como opção, não requisito. | O app não precisa subir infraestrutura nova; a garantia vem da transação junto com os dados do app (padrão outbox). |
| P5 | Cada módulo fecha com fase de testes de segurança própria **e** a fase transversal [`seguranca/`](seguranca/README.md) no fim. | Pedido do usuário ("testes extensivos de segurança nessas implementações"). |

Regras de execução (iguais às do identity): cada fase termina com `go vet` + `go test -race` verdes em todos os
módulos tocados, checklist marcado no README do plano e no arquivo da fase, entrada no `CHANGELOG.md` e **um commit +
push na `main`**, seguido do commit que registra o hash.
