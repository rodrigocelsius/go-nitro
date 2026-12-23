# Hooks do Resource

**Idioma:** [Português](resource-hooks.md) · [English](../../guide/resource-hooks.md)

Os hooks do `ResourceConfig` rodam em volta dos handlers de CRUD gerados.

| Hook | Quando |
|------|--------|
| `BeforeWrite` | Criação **e** atualização, depois de limpar `readonly`/`computed` e aplicar defaults |
| `BeforeCreate` / `BeforeUpdate` | Depois do `BeforeWrite`, antes do repositório |
| `AfterCreate` / `AfterUpdate` | Depois de gravar |
| `BeforeDelete` | Depois da checagem de acesso, antes de excluir (veto, cascata) |
| `AfterDelete` | Depois de excluir |
| `OnMutate` | Depois de qualquer escrita (`"create"` \| `"update"` \| `"delete"`) |
| `AfterCommit` | Depois do commit, fora da transação (fila, e-mail); não pode falhar a requisição |

**Atômicos por convenção:** com repositório BLinq, um Resource com qualquer hook de escrita roda tudo em **uma
transação**. Erro no hook desfaz a escrita, e toda chamada de Store com o `ctx` do hook participa. `NoTx: true` desliga.
Detalhes: [transações](transactions.md).

## Hooks tipados

Os hooks recebem `any`. Três funções entregam o tipo do model, sem type assertion:

| Função | Para |
|--------|------|
| `nitro.On(func(ctx, *T) error)` | `BeforeWrite`, `BeforeCreate`, `AfterCreate`, `BeforeUpdate`, `AfterUpdate` |
| `nitro.OnSaved(func(ctx, action string, *T))` | `AfterCommit` de criações e atualizações |
| `nitro.Owner(func(*nitro.Ctx, *T) bool)` | `OwnerCheck` |

`T` precisa ser o model do Resource; outro tipo responde `500` (hooks) ou nega o acesso (`Owner`).

## Campos derivados

```go
type Album struct {
    nitro.Model
    ArtistID   *nitro.UUID
    ArtistName string `computed:"true"` // o cliente não grava
}

BeforeWrite: nitro.On(func(ctx context.Context, a *Album) error {
    return nitro.FillStringFrom(ctx, artists, a.ArtistID, &a.ArtistName, func(ar *Artist) string { return ar.Name })
}),
```

## Linha relacionada na criação

```go
app.Resource(&Order{}, store, &nitro.ResourceConfig{
    AfterCreate: nitro.On(func(ctx context.Context, o *Order) error {
        return invoices.Create(ctx, &Invoice{OrderID: o.ID, Amount: o.Total, Status: "open"})
    }),
})
```

- A entidade é o mesmo ponteiro gravado, já com ID e datas.
- Um erro falha a requisição e desfaz o pedido **e** a fatura.
- Use o `ctx` do hook em toda chamada de Store: é ele que participa da transação.
- O que só pode acontecer com os dados salvos vai em `AfterCommit`.

Exemplo: [`after-create`](../../../examples/resource/after-create/). Para aprovar, cancelar etc., use
[Commands](business-resource.md). Segurança: [resource-security](resource-security.md).
