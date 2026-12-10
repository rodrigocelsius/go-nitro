# S3 — Fuzz, concorrência e ferramentas

- [ ] Alvos de fuzz (`go test -fuzz`): verificação Standard Webhooks e HMAC, parsing de cabeçalhos de assinatura dos provedores, classificador de IP do `safehttp`, `ValidateURL`, templates do notify com dados arbitrários, token de descadastro, montagem de fatura e proporcional (invariantes), parsing de dinheiro; corpus inicial versionado; 1 min por alvo no CI de PR e 30 min no job noturno.
- [ ] Concorrência: testes de corrida (entrega única de webhook/notificação, cobrança única, cupom, refresh do identity, MFA) com `-race -count=50` e 16+ goroutines em Postgres real.
  - Herdado do S2 (F6): o limite de envios por destinatário do notify (`NOTIFY_RATE_LIMIT`) deixa passar envios a mais sob concorrência; tornar a contagem atômica (reserva na transação da entrega) e cobrir com corrida.
- [ ] Ferramentas: `govulncheck` em todos os módulos, `gosec` (regras relevantes, falsos positivos documentados), `staticcheck`, revisão de dependências (licenças e advisories), checagem de segredos no repositório.
- [ ] CI: job `security` (govulncheck + fuzz curto) e job noturno (fuzz longo + corridas longas).

## Conclusão

- Status: ⬜
- Commit: —
