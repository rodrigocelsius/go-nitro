# Regras de negócio no Resource (Commands, Queries, Rules)

**Idioma:** [Português](business-resource.md) · [English](../../guide/business-resource.md)

O `ResourceConfig` acrescenta operações de negócio ao CRUD do `app.Resource`.

## Quando usar o quê

| Necessidade | Use |
|-------------|-----|
| Criar, atualizar e excluir | CRUD (`app.Resource`) |
| Sempre criar uma linha relacionada no POST | hook `AfterCreate`: [resource-hooks](resource-hooks.md) e `examples/resource/after-create` |
| Ação de negócio com nome (aprovar, cancelar) | `Commands` |
| Leitura com nome (pendentes, exportação) | `Queries` |
| Bloquear ações conforme o estado da entidade | `Rules` |
| Gravar em várias tabelas | a transação do Command ou `db.InTx`: [transações](transactions.md) |
| Cabeçalho + itens (venda + itens) | `sqladapter.Related`, abaixo, e `examples/resource/pos-sales` |

## ResourceConfig

```go
app.Resource(&model.Order{}, store, &nitro.ResourceConfig{
    Filterable: []string{"status"},
    Middleware: []nitro.Handler{nitro.JWTMiddleware(auth.Provider())},

    Rules: nitro.Rules(order.NotCancelled),

    Commands: nitro.Commands(
        nitro.Cmd("place", order.Place(db)),      // POST /orders/place
        nitro.Cmd("submit", order.Submit(repo)),  // POST /orders/:id/submit
        nitro.Cmd("approve", order.Approve(db)).  // POST /orders/:id/approve
            When(order.HighValue).
            Roles("manager"),
        nitro.Cmd("cancel", order.Cancel(repo)),
    ),

    Queries: nitro.Queries(
        nitro.Q("pending", order.Pending(repo)),  // GET /orders/queries/pending
    ),
})
```

Cada função de caso de uso recebe sua dependência e devolve a closure que o framework chama: sem struct de serviço e
sem ligação extra.

## Dono do registro (`OwnerCheck`)

O CRUD padrão **não** restringe `Get`/`Update`/`Delete` a quem chamou: qualquer requisição autenticada que conheça um
`:id` lê, altera ou remove a linha (IDOR). O `JWTMiddleware` prova *quem* chama, não que o registro é *dele*.

O `OwnerCheck` fecha essa brecha. Ele roda depois de carregar a entidade e antes de devolvê-la ou alterá-la; `false`
responde `404` (não `403`), para não revelar que o registro existe:

```go
app.Resource(&model.Order{}, store, &nitro.ResourceConfig{
    Middleware: []nitro.Handler{nitro.JWTMiddleware(auth.Provider())},
    OwnerCheck: nitro.Owner(func(c *nitro.Ctx, o *model.Order) bool {
        return o.UserID == c.UserID()
    }),
})
```

O `List` não passa pelo `OwnerCheck` (não carrega uma entidade por id): restrinja com um middleware que injeta o id do
usuário como filtro fixo, ou troque a rota com `ResourceConfig.Replace`.

## Assinaturas de Command

A rota e o corpo saem da assinatura da função:

| Assinatura | Rota | Corpo |
|------------|------|-------|
| `func(ctx, in Input) (T, error)` | `POST /{nome}` | sim → `201 Created` |
| `func(ctx, id string) (T, error)` | `POST /:id/{nome}` | não |
| `func(ctx, id string, in Input) (T, error)` | `POST /:id/{nome}` | sim |

Qualquer outra assinatura é erro de configuração: `Listen` / `app.Run` avisam na inicialização.

## Rules e Roles

- **`Rules`**: `func(*T) error`, depois de carregar por `:id` e antes do Command.
- **`.Roles("manager")`**: quem chama precisa ter um dos papéis, em commands com e sem `:id`; senão, `403`.
- **`.When(fn).Roles("manager")`** (commands com `:id`): o papel só é exigido quando `fn(entidade)` é verdadeiro.

Os papéis vêm das claims, então exigem um middleware de autenticação no Resource ou no grupo.

## Queries

```go
func Pending(repo Repository) func(ctx context.Context, page nitro.Page) ([]model.Order, error)
```

`nitro.Page` vem de `?page=` e `?per_page=` (padrões 1 e 20).

## Listagem: query estrita e cursor

```go
app.Resource(&Order{}, store, &nitro.ResourceConfig{
    Filterable:   []string{"status", "total"},
    Sortable:     []string{"created_at", "total"},
    DefaultSort:  "-created_at",
    StrictQuery:  true,            // parâmetro desconhecido → 400, em vez da lista inteira
    AllowQuery:   []string{"_ts"}, // parâmetros extras tolerados
    CursorPaging: true,
})
```

- **`StrictQuery`**: por padrão, um parâmetro desconhecido é ignorado, então `?staus=paid` (erro de digitação) devolve
  a lista toda. Com ele, a resposta é `400 {"code":"UNKNOWN_QUERY_PARAM"}`; `?sort` fora de `Sortable` responde
  `400 {"code":"INVALID_SORT"}`.
- **`CursorPaging`**: `?page=N` custa `OFFSET` + `COUNT(*)`, que crescem com a tabela, e linhas novas deslocam as
  páginas. Com ele, a lista traz `next_cursor` enquanto houver próxima página; devolva-o em `?cursor=<token>` (ou comece
  com `?cursor=start`). O cursor só vale para o `sort` em que foi emitido; filtros e tenant valem em todas as páginas.
  As colunas de ordenação devem ser `NOT NULL`, e um índice em `(coluna, id)` mantém cada página barata.

## Gravação em várias tabelas

Com repositório BLinq, cada Command roda em **uma transação** (`NoTx` desliga): toda chamada de Store com o `ctx` do
Command participa dela, um erro desfaz tudo e a resposta só é escrita depois do `COMMIT`.

```go
func Place(orders *sqladapter.Store[model.Order], invoices *sqladapter.Store[model.Invoice]) func(ctx context.Context, in PlaceInput) (*model.Order, error) {
    return func(ctx context.Context, in PlaceInput) (*model.Order, error) {
        o, err := orders.CreateOne(ctx, &model.Order{CustomerID: in.CustomerID, Total: in.Total})
        if err != nil {
            return nil, err
        }
        if _, err := invoices.CreateOne(ctx, &model.Invoice{OrderID: o.ID, Amount: o.Total}); err != nil {
            return nil, err // o pedido também é desfeito
        }
        nitro.AfterCommit(ctx, func(ctx context.Context) { notify(o) }) // depois do COMMIT
        return o, nil
    }
}
```

## Cabeçalho + itens (`sqladapter.Related`)

`Related` registra o pai como um Resource comum **e** liga a tabela filha por convenção:

```go
type Sale struct {
    nitro.Model
    CustomerName string
    Total        float64
    Items        []SaleItem `json:"items" db:"-"` // entrada aninhada do POST /sales
}

type SaleItem struct {
    nitro.Model
    SaleID    nitro.UUID // FK: snake_case(Sale) + "_id"
    SKU       string
    Quantity  int
    UnitPrice float64
    Subtotal  float64
}

func recalcSale(sale *Sale, items []SaleItem) {
    sale.Total = nitro.SumBy(items, func(item *SaleItem) float64 {
        item.Subtotal = float64(item.Quantity) * item.UnitPrice
        return item.Subtotal
    })
}

sqladapter.Related(app, db, recalcSale, &nitro.ResourceConfig{Rules: nitro.Rules(NotVoided)})
```

| Rota | O quê |
|------|-------|
| `POST /sales` | Cria a venda e os itens em uma transação e recalcula |
| `GET /sales`, `GET`/`PATCH`/`DELETE /sales/:id` | CRUD comum da venda |
| `GET /sales/:id/sale_items` | Itens da venda |
| `POST /sales/:id/sale_items` | Acrescenta um item e recalcula, em uma transação |
| `PATCH /sales/:id/sale_items/:childID` | Altera um item e recalcula, em uma transação |

O pai precisa ter exatamente um campo `[]Filho` com `db:"-"`; o filho, a coluna da FK. A função de recálculo recebe o
pai e **todos** os itens atuais, dentro da mesma transação, e pode alterar os dois. `sqladapter.RepositoryFor[Sale](db)`
devolve o repositório tipado para usar nos Commands.

## Exemplos

[`order-business`](../../../examples/resource/order-business/) · [`commands`](../../../examples/resource/commands/) ·
[`after-create`](../../../examples/resource/after-create/) · [`pos-sales`](../../../examples/resource/pos-sales/)
