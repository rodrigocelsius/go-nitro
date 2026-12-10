# S2 — Suítes de ataque

Testes de ponta a ponta sobre um app de exemplo com os quatro módulos (memória, SQLite e Postgres).

- [x] **Autorização/IDOR:** matriz gerada de todas as rotas (`nitrogen routes`) × papéis × tenants × anônimo; toda resposta conferida contra a política esperada; ids de outro tenant sempre 404.
- [x] **SSRF:** endpoints de webhook, alvos de chat, Web Push e URLs de retorno de checkout contra a lista completa de faixas (IPv4 decimal/octal/hex, IPv6 e formas abreviadas, IPv4 mapeado, NAT64, 6to4, Teredo, `0.0.0.0`, `[::]`, metadados 169.254.169.254 e `fd00:ec2::254`), DNS rebinding com resolvedor controlado, redirecionamentos, userinfo (`http://a@127.0.0.1`), portas.
- [x] **Replay e falsificação:** webhooks de entrada (Standard Webhooks, HMAC), webhooks de cada provedor de pagamento (assinatura inválida, antiga, repetida, valor/moeda divergente, evento de outra conta), tokens do identity e de descadastro.
- [x] **Injeção:** XSS em feed, e-mail e fatura HTML; CRLF em cabeçalhos de e-mail e HTTP; JSON malformado/profundo; campos extras (mass assignment) nas rotas de gestão.
- [x] **Lógica de negócio:** troca de plano ida-e-volta para ganhar crédito, cupom além do limite, uso negativo ou enorme, cancelamento e retomada no limite do período, entitlement depois de `suspended`, assinatura de outro dono.
- [x] **Abuso/DoS:** limites de corpo, de paginação, de SSE, de endpoints por tenant, de envio por destinatário, de tentativas de login/MFA/cupom; respostas lentas e enormes nos destinos.
- [x] **Integrações:** e-mail de reset do identity entregue pelo notify não vaza token em log; evento de billing para webhook não leva dados de outro tenant; desativação de conta no identity corta feed/SSE.

## Notas

App de teste: `examples/v1/saas` (gerado pelo CLI com os quatro módulos), suítes em
`examples/v1/saas/cmd/server/security_*_test.go`, em SQLite sempre e em Postgres com `NITRO_TEST_POSTGRES_URL`
(o modo memória fica coberto pelas suítes de cada módulo). Testes: `TestAuthorizationMatrix`, `TestSudo`,
`TestSSRFEntryPoints`, `TestSSRFDelivery`, `TestOpenRedirect`, `TestPaymentNotificationForgery`,
`TestUnsubscribeTokens`, `TestXSS`, `TestCRLF`, `TestMassAssignment`, `TestMalformedBodies`, `TestLimits`,
`TestIPRateLimit`, `TestSlowAndHugeReceivers`, `TestResetTokenThroughNotify`,
`TestBillingEventsReachOnlyTheirOwner`, `TestSecretsStayHidden`, `TestDisabledAccountLosesFeedAndStream`,
`TestBillingAdminAcrossTenants`; nos módulos, `billing: TestSecurityBusinessLogic`,
`identity: TestRoleGrantsNeedSudo`, `TestSessionCheck`, `notify: TestStreamCheck`,
`TestSecuritySensitiveData`.

Achados (corrigidos na fase, decisão S-D3, exceto F6):

| # | Sev. | Achado | Correção |
|---|------|--------|----------|
| F1 | P1 | Atribuir papel (`/admin/accounts/:id/roles`, `/orgs/:org/members/:account/roles`) e convidar não exigiam sudo | `requireSudo` em `AddMemberRole`, `Invite` e `hAdminAssign` |
| F2 | P2 | Sem `BILLING_APP_URL`, URL de retorno do método de pagamento aceitava qualquer host (open redirect) | Fora de desenvolvimento exige `BILLING_APP_URL` |
| F3 | P2 | `ValidateURL` aceitava IPv4 em forma não canônica (`127.1`, `0x7f.1`), que a resolução transforma em loopback | Host com último rótulo numérico é recusado |
| F4 | P3 | Tentativa bloqueada por SSRF gravava o IP resolvido no log de entregas (webhooks, notify) | Erro genérico `ErrBlockedAddress` |
| F5 | P3 | E-mail do cliente do billing aceitava nome e várias formas (`"x" <a@b>`) | Um endereço simples |
| F6 | P3 | Limite de envios do notify por destinatário é furável sob concorrência (contar e enviar não é atômico) | Levado ao S3 (T-21) |
| F7 | P1 | Link de reset do identity ficava legível em `ntf_notifications.data` | Tipos `notify.Sensitive()` selados em repouso; `auth.message` gerado assim |
| F8 | P2 | Stream SSE seguia aberto após desativar a conta (até 30 min) | `identity.SessionCheck` + `notify.StreamCheck`, ligados pelo `nitrogen install notify` |

Observações (sem correção): API key pode ler o feed pessoal (destinatário `api_key:…`, sem dados de usuário);
sem organizações, `BILLING_OWNER=tenant` dá 401 a quem não tem tenant (DX); a categoria `billing` do notify é
obrigatória por causa de `payment_failed`.

## Conclusão

- Status: ✅
- Commit: `bfb1e25`
