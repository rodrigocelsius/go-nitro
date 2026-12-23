# Tags dos models (`json` / `db`)

**Idioma:** [Português](models.md) · [English](../../guide/models.md)

As tags `json` e `db` são opcionais. Declare só o que quiser diferente; o que faltar usa uma única convenção:
**snake_case do nome do campo Go**.

## A regra

A chave JSON e a coluna são resolvidas **separadamente**:

| Você escreve | Chave JSON | Coluna |
|--------------|------------|--------|
| `Message string` | `message` | `message` |
| ``Message string `db:"messages"` `` | `message` | `messages` |
| ``Message string `json:"msg"` `` | `msg` | `message` |
| ``Message string `json:"-"` `` | fora do JSON | `message` |
| ``Message string `db:"-"` `` | `message` | não é gravado |

A tag explícita sempre vence, e uma não influencia a outra. Siglas contam como uma palavra: `UnitPriceUSD` →
`unit_price_usd`, `OrderID` → `order_id`, `HTTPStatus` → `http_status`. O algoritmo é o de `nitro.SnakeCase`.

```go
type Sale struct {
    nitro.Model
    CustomerName string     `validate:"required"` // customer_name
    Status       string     `default:"open"`      // status
    Total        float64                          // total
    Items        []SaleItem `json:"items" db:"-"` // só no JSON
}
```

Vale para a persistência, o JSON de entrada e saída, o metamodelo BLinq e os filtros do Resource.

## Campos que o cliente não pode gravar

O `app.Resource` liga o corpo da requisição direto ao model. Sem proteção, **qualquer campo exportado pode ser gravado
pelo cliente** (mass assignment, CWE-915): `{"name":"x","is_admin":true}` persistiria `IsAdmin`.

Marque com `readonly:"true"` ou `computed:"true"` (mesma proteção; prefira `computed` para valores derivados). O
framework limpa o campo depois do bind, **antes** de qualquer hook, e em um PATCH restaura o valor anterior:

```go
type User struct {
    nitro.Model
    Email   string `validate:"required,email"`
    IsAdmin bool   `readonly:"true"` // nunca vem do corpo
}

type Album struct {
    nitro.Model
    ArtistID   string
    ArtistName string `computed:"true"` // preenchido no BeforeWrite
}
```

**`ID`, `CreatedAt`, `UpdatedAt` e `DeletedAt` não precisam de tag**: pertencem ao servidor. O cliente não escolhe a
chave, não altera datas e não cria uma linha já excluída. Um `ID` string com `AutoID: false` (chave natural) continua
vindo do corpo.

Para dar o valor real, use `BeforeWrite` (criação **e** atualização), `BeforeCreate` ou `BeforeUpdate`:

```go
BeforeWrite: nitro.On(func(ctx context.Context, a *Album) error {
    return nitro.FillStringFrom(ctx, artists, a.ArtistID, &a.ArtistName,
        func(ar *Artist) string { return ar.Name })
}),
```

Faça isso em todo campo que represente privilégio, posse ou dinheiro.

## Desempenho

Models com as duas tags em todos os campos não pagam nada: o JSON segue pelo `encoding/json` direto. A troca de nomes só
roda em tipos com ao menos um campo sem tag.
