# B1 — Domínio

- [x] Porte de `pgharbor/modules/billing/internal/domain/billing` para `billing/domain`: valores (unidades menores, milionésimos), preço por tipo, proporcional, montagem da fatura (recorrentes, excedente, avulsos, cupom, créditos), créditos com validade, cupons, agenda de dunning, limite de gasto.
- [x] Mudanças do porte: quantidade em milésimos (`int64`), ciclo anual, checagem de overflow, arredondamento documentado.
- [x] Testes portados + testes de propriedade (fuzz): soma das linhas = total, total ≥ 0 (saldo negativo vira crédito), proporcional de troca ida-e-volta não gera dinheiro, créditos consumidos por validade.

Notas:
- Arredondamento meio-para-longe-do-zero, uma vez por linha.
- Os produtos passam por `big.Int` e devolvem `ErrOverflow`.
- `Amount(milésimos, micros, moeda)` respeita o expoente ISO 4217 (JPY 0, KWD 3).
- Os períodos ficam ancorados no dia de início: 31/jan → 28/fev → 31/mar; 29/fev anual → 28/fev.
- Cobranças negativas além do total viram saldo (`balance`), que o serviço credita.
- Fuzz:
  - `FuzzInvoice`: as linhas somam o subtotal; total, desconto e saldo nunca são negativos;
    total + crédito − saldo = subtotal − desconto; nenhum crédito é usado além do restante.
  - `FuzzProrateRoundTrip`: subir e descer de plano no mesmo instante soma zero, e o proporcional nunca passa
    da diferença. Somado ao ajuste em atraso, cobre exatamente a diferença do período.
  - Milhões de execuções sem achados.

## Conclusão

- Status: ✅
- Commit: (este commit)
