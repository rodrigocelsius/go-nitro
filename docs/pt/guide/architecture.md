# Arquitetura

**Idioma:** [Português](architecture.md) · [English](../../guide/architecture.md)

O Nitro segue Clean Architecture: as dependências apontam para dentro, e o centro não conhece HTTP, SQL nem fornecedores.

```text
        seu app ──► nitro (pacote raiz: a API pública)
                      │ monta
     ┌────────────────┼─────────────────┐
     ▼                ▼                 ▼
 adapters/          data/            modules/        ← detalhes: fasthttp, Redis, Postgres, Stripe…
     │                │                 │
     └────────────────┼─────────────────┘
                      ▼
           core/usecases ──► core/ports ──► core/domain      ← só biblioteca padrão
```

| Diretório | O que vai nele | Pode importar |
|-----------|----------------|---------------|
| `core/domain` | Tipos e erros: `Ctx`, `Model`, `Claims`, dinheiro, unidades | biblioteca padrão |
| `core/ports` | Interfaces que o lado de fora implementa: servidor, repositório, cache, fila, auth | `domain` |
| `core/usecases` | CRUD do Resource, validação, transform, fluxos de auth, nomes JSON | `domain`, `ports` |
| `core/{queue,scheduler,resilience,uuid,convert}` | Peças pequenas | biblioteca padrão, `core` |
| `adapters/` | Uma implementação por tecnologia; um módulo por dependência | `core` |
| `data/`, `blinq/` | Gateway, stores SQL e a DSL de consultas | `core` |
| `modules/` | Funcionalidades opcionais, com tabelas, rotas e instalador próprios | o framework |
| pacote raiz | A API que os apps importam: monta os adapters, sem regras próprias | tudo, menos `modules/` |

O `core/go.mod` não tem nenhuma linha `require`, então o próprio compilador garante a primeira regra: uma dependência
não entra sem ser notada.

## Por que vários módulos

Um módulo é uma unidade de dependência. Um app que não usa S3, SAML ou Kafka não baixa nada disso. Tudo o que traz
biblioteca de terceiros é um módulo próprio; o que não traz fica junto (`core`).

As linhas `require`/`replace` entre eles são geradas por `internal/tools/modsync` a partir dos imports, e o CI falha
quando estão desatualizadas.

## Onde colocar o seu código

O `nitrogen new` cria a mesma forma no app, e ela é opcional: um CRUD simples precisa só de um model e uma rota.

```text
cmd/server/main.go        montagem: config, banco, app.Run()
internal/model            entidades
internal/handler          rotas (finas)
internal/usecase          regras além do CRUD
internal/repository       stores BLinq
```

## Decisões da versão 3

- **`pkg/` virou a raiz.** O import é `go-nitro/v3`, sem sufixo para lembrar.
- **Oito módulos internos viraram o `core`.** Sempre foram lançados juntos e não tinham dependências: separados, só
  multiplicavam arquivos `go.mod`.
- **As funcionalidades opcionais foram para `modules/`.** A raiz mostra o que o framework é; `modules/` mostra o que dá
  para acrescentar.
- **Nenhuma biblioteca foi reescrita.** Um hello world sem símbolos tem 15,5 MB, ou 13,2 MB sem os brokers (build tags
  `nitro_nonats`, `nitro_nokafka`, `nitro_noamqp`). O que sobra é o fasthttp, seus compressores e a biblioteca de JWT,
  todos mantidos e muito revisados; versões próprias trariam risco, não valor.
