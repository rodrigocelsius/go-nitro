# B1 — Domínio

- [ ] Porte de `pgharbor/modules/billing/internal/domain/billing` para `billing/domain`: valores (unidades menores, milionésimos), preço por tipo, proporcional, montagem da fatura (recorrentes, excedente, avulsos, cupom, créditos), créditos com validade, cupons, agenda de dunning, limite de gasto.
- [ ] Mudanças do porte: quantidade em milésimos (`int64`), ciclo anual, checagem de overflow, arredondamento documentado.
- [ ] Testes portados + testes de propriedade (fuzz): soma das linhas = total, total ≥ 0 (saldo negativo vira crédito), proporcional de troca ida-e-volta não gera dinheiro, créditos consumidos por validade.

## Conclusão

- Status: ⬜
- Commit: —
