# S3 — Fuzz, concorrência e ferramentas

- [x] Alvos de fuzz (`go test -fuzz`): verificação Standard Webhooks e HMAC, parsing de cabeçalhos de assinatura dos provedores, classificador de IP do `safehttp`, `ValidateURL`, templates do notify com dados arbitrários, token de descadastro, montagem de fatura e proporcional (invariantes), parsing de dinheiro; corpus inicial versionado; 1 min por alvo no CI de PR e 30 min no job noturno.
- [x] Concorrência: testes de corrida (entrega única de webhook/notificação, cobrança única, cupom, refresh do identity, MFA) com `-race -count=50` e 16+ goroutines em Postgres real.
  - Herdado do S2 (F6): o limite de envios por destinatário do notify (`NOTIFY_RATE_LIMIT`) deixa passar envios a mais sob concorrência; tornar a contagem atômica (reserva na transação da entrega) e cobrir com corrida.
- [x] Ferramentas: `govulncheck` em todos os módulos, `gosec` (regras relevantes, falsos positivos documentados), `staticcheck`, revisão de dependências (licenças e advisories), checagem de segredos no repositório.
- [x] CI: job `security` (govulncheck + fuzz curto) e job noturno (fuzz longo + corridas longas).

## Notas

**Fuzz.** 17 alvos nos módulos: `webhooks/signature` (`FuzzVerify`, `FuzzVerifyEd25519`), `billing/internal/sig`
(`FuzzVerify`, `FuzzParseDecimal`), provedores (`stripe: FuzzWebhook`, `mercadopago: FuzzVerify`,
`billing: FuzzManualWebhook` e o novo `asaas: FuzzWebhook`, que também varia a resposta da API), `safehttp`
(`FuzzIsPublic`, `FuzzValidateURL`), `notify` (`FuzzTemplateData`, `FuzzUnsubscribeToken`, `mail: FuzzRenderHeaders`),
`billing/domain` (`FuzzInvoice`, `FuzzProrateRoundTrip`), `webhooks: FuzzCursor`, `identity/otp: FuzzNormalize`.
O corpus versionado é o `f.Add` de cada alvo, mais as entradas que já falharam, em `testdata/fuzz/` (regressão).
CI: job `security` (1 min por alvo, por módulo) e `.github/workflows/nightly.yml` (30 min por alvo, em matriz).

**Concorrência** (`-race -count=50`, Postgres 17, 16 goroutines e duas instâncias): `identity/sqlstore:
TestRaceRefreshRotation`, `TestRaceMFACodes` (TOTP e código de recuperação), `TestRaceEmailLinks` (link de login
e de reset); `billing/sqlstore: TestRaceCoupons`, `TestRacePaymentNotifications`, `TestRaceRounds` (também no
`MemoryStore`), `TestPostgresFlow`; `notify/sqlstore: TestDispatchersOnPostgres`, `StoreSuite/SendSlots`
(32 goroutines); `webhooks/sqlstore: TestDispatchersOnPostgres` (4 réplicas × 4 workers). Todos verdes nas 50
rodadas, sem data race. No nightly com um serviço Postgres, junto das suítes do `examples/v1/saas`.

**Ferramentas.**
- `govulncheck`: nenhuma dependência afetada; só GO-2026-6859 (`net/http` da biblioteca padrão, toolchain local
  1.26.10, corrigida na 1.26.11). O CI usa `go-version: stable`; o release pede Go ≥ 1.26.11.
- `staticcheck`: limpo.
- `gosec`: 15 ocorrências, 1 real (G115 em `notify/template.go`, corrigida); as demais marcadas no código com
  `#nosec` e o motivo: SHA-1 do TOTP (RFC 6238) e da API Pwned Passwords, jitter de retry com `math/rand`, tamanhos
  já limitados, o segredo do MFA selado logo depois, um placeholder da suíte de conformidade; os G104 viraram
  `_ = conn.Close()`. Roda no job `security`.
- Licenças (`go-licenses`): MIT, Apache-2.0, BSD-2/3-Clause e um MPL-2.0 (`go-sql-driver/mysql`, via o adaptador
  SQL, sem modificação: compatível).
- Segredos (`gitleaks`, histórico inteiro): 9 ocorrências, todas dados de teste ou de documentação (segredo de
  exemplo da especificação Standard Webhooks, JWT `alg:none` de teste, `notifytest.Secret`, tokens de README),
  registradas em `.gitleaksignore`. Job `secrets` no CI.

Achados (corrigidos na fase):

| # | Sev. | Achado | Correção |
|---|------|--------|----------|
| F6 | P3 | (do S2) o limite de envios por destinatário do notify deixava passar a mais sob concorrência | Vagas atômicas: `Store.TakeSendSlot`/`ReleaseSendSlot` no lugar de `CountSent`; tabela `ntf_rate_slots` |
| F9 | P3 | No Postgres, o mesmo cupom aplicado em paralelo ao mesmo dono contava vários resgates (gastava `MaxRedemptions`) | `Store.LockOwner` trava a linha do cliente no início das mudanças do dono |
| F10 | P3 | asaas e mercadopago aceitavam pagamento com valor 0 vindo da API como evento "pago" (o núcleo já recusava por divergir da fatura) | Valor ≤ 0 é recusado no provedor |
| F11 | P3 | `money` nos templates do notify convertia `uint64` > `MaxInt64` e `float64` NaN/Inf para valores negativos ou indefinidos | Fora da faixa é erro de renderização |

## Conclusão

- Status: ✅
- Commit: `79e8d26`
