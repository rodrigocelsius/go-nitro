# Webhooks (`webhooks`)

**Idioma:** [English](../../guide/webhooks.md) · [Português](webhooks.md)

Webhooks de saída para apps go-nitro, compatíveis com [Standard Webhooks](https://www.standardwebhooks.com/):
catálogo de eventos, `Publish` dentro da transação do app (outbox), dispatcher com novas tentativas, backoff e
circuit breaker que qualquer número de réplicas pode rodar, entregas assinadas (HMAC e, opcionalmente, Ed25519),
cliente HTTP protegido contra SSRF, rotação de segredo, desativação de endpoints que falham sem parar, API de
gestão por tenant e middlewares que verificam webhooks **de entrada**. Exemplo:
[`examples/modules/webhooks`](../../../examples/modules/webhooks/).

Use quando o app avisa outros sistemas. Para volume muito alto (milhões de mensagens por dia) ou um portal
hospedado, um serviço dedicado (Svix, Convoy, Hook0) serve melhor; o formato da carga é o mesmo.

## Instalação

```bash
nitrogen install postgresql   # opcional: mensagens no banco (tabelas wh_*), publicadas nas suas transações
nitrogen install identity     # opcional: monta a API de gestão atrás de sessões e permissões
nitrogen install webhooks
```

Adiciona `WEBHOOKS_SECRET` (aleatório, só no `.env`) e `WEBHOOKS_DEVELOPMENT=true` (aceita `http://` e receptores
locais; `false` no `.env.example`), o campo `Webhooks webhooks.Config` no config, `internal/webhooks/` (o catálogo
em `events.go`, `Setup` em `setup.go`) e a chamada em `cmd/server/main.go`. Com identity, declara
`webhooks.read` e `webhooks.manage` em `internal/auth/roles.go` (o `"*"` do `admin` cobre as duas).

## Ligação

```go
var Events = webhooks.Define(
    webhooks.Event("order.created", "An order was placed", Order{}), // carga de exemplo, mostrada em GET /event-types
    webhooks.Event("order.paid", "An order was paid", Order{}),
)

wh, err := webhooks.New(cfg.Webhooks,
    webhooks.WithCatalog(Events),
    webhooks.WithStore(sqlstore.New(db)), // padrão: memória
)
_ = sqlstore.Migrate(ctx, db)              // tabelas wh_*, idempotente
wh.Mount(app, "/webhooks", webhooks.Use(id.Middleware()),
    webhooks.TenantOf(tenantOf), webhooks.AuthorizeWith(authorize)) // veja "API de gestão"
go wh.Start(ctx)                            // dispatcher: workers + manutenção

// num caso de uso, na mesma transação da regra de negócio
err = db.InTx(ctx, func(ctx context.Context) error {
    if err := orders.Insert(ctx, o); err != nil {
        return err
    }
    _, err := wh.Publish(ctx, tenantID, "order.created", o, webhooks.Key(o.ID))
    return err
})
```

- **Outbox.** `Publish` dentro do `db.InTx` grava a mensagem e as entregas junto com o pedido: ou os dois
  confirmam, ou nenhum. O dispatcher é acordado depois do commit.
- **Catálogo.** Nomes em minúsculas com pontos (`invoice.paid`); `New` recusa catálogo inválido e `Publish`, tipo
  não declarado. `webhook.test` está sempre declarado (o botão de teste).
- **Idempotência.** `webhooks.Key(k)` faz um `Publish` repetido (por tenant) devolver a primeira mensagem.
- **Tenants.** Endpoints e mensagens pertencem a um tenant; a mensagem vai para os endpoints ativos do tenant
  inscritos no tipo. Apps de um tenant só usam `""`.

## Configuração

| Env | Padrão | Significado |
|-----|--------|-------------|
| `WEBHOOKS_SECRET` | — (obrigatório, ≥ 32 bytes) | Sela os segredos dos endpoints (AES-256-GCM, chave por HKDF). Mantenha estável |
| `WEBHOOKS_DEVELOPMENT` | `false` | Aceita `http://` e receptores privados/loopback. Nunca em produção |
| `WEBHOOKS_WORKERS` | `4` | Entregas simultâneas por processo |
| `WEBHOOKS_TIMEOUT` | `15s` | Por tentativa (conexão + resposta) |
| `WEBHOOKS_SCHEDULE` | `5s,5m,30m,2h,5h,10h,10h` | Espera antes de cada nova tentativa, depois de uma primeira imediata |
| `WEBHOOKS_JITTER` | `0.2` | Fração ± aplicada a cada espera (negativo: nenhuma) |
| `WEBHOOKS_MAX_PAYLOAD` | `262144` | Maior carga que o `Publish` aceita |
| `WEBHOOKS_MAX_RESPONSE` | `4096` | Bytes da resposta do receptor guardados na tentativa |
| `WEBHOOKS_MAX_ENDPOINTS` | `20` | Endpoints por tenant |
| `WEBHOOKS_DISABLE_AFTER` | `120h` | Endpoint falhando por esse tempo é desativado (`endpoint.disabled`, motivo `failing`) |
| `WEBHOOKS_RETENTION` | `720h` | Mensagens e tentativas mais velhas que isso são apagadas |
| `WEBHOOKS_ROTATION_OVERLAP` | `24h` | Depois da rotação, o segredo anterior também assina |
| `WEBHOOKS_SIGNING_KEY` | — | Chave Ed25519 `whsk_…`: acrescenta a assinatura `v1a` a toda entrega |
| `WEBHOOKS_LEASE`, `WEBHOOKS_POLL_INTERVAL` | timeout + 30 s, `1s` | Lease da entrega e consulta ociosa |
| `WEBHOOKS_BREAKER_THRESHOLD`, `WEBHOOKS_BREAKER_COOLDOWN` | `5`, `30s` | Circuit breaker por endpoint |

## Entregas

Cada entrega é um `POST` com o corpo JSON `{"type", "timestamp", "data"}` e os cabeçalhos `webhook-id` (id da
mensagem, igual em toda tentativa: o receptor deduplica por ele), `webhook-timestamp` e `webhook-signature`
(`v1,<base64 do HMAC-SHA256 de id.timestamp.corpo>`, uma por segredo ativo, mais `v1a,…` com chave de
assinatura).

- **Sucesso** é qualquer 2xx. Redirecionamentos não são seguidos. **410 Gone** desativa o endpoint (motivo
  `gone`). **429/503** com `Retry-After` são respeitados, limitados ao maior passo do schedule. Qualquer outra
  coisa, timeout ou erro de rede volta pelo schedule; depois do último passo a entrega falha e `message.failed`
  é emitido.
- **Ordem** não é garantida (como no Svix e no Stripe).
- **Réplicas.** Cada réplica roda `Start`; as entregas são reservadas com `UPDATE` condicional, então cada uma
  vai por uma réplica de cada vez. Se uma réplica morre no meio, o lease vence e outra envia.
- **Circuit breaker.** Depois de `BreakerThreshold` falhas seguidas, as entregas do endpoint esperam
  `BreakerCooldown` em vez de se acumularem nele.

### Outro formato para um endpoint

Um receptor escrito para outro provedor pode manter o código: declare um formato, e o endpoint o escolhe pelo nome
(`format` na API de gestão). A assinatura é a mesma do Standard Webhooks, sobre o corpo enviado.

```go
wh, _ := webhooks.New(cfg, webhooks.WithFormat("acme", webhooks.Format{
    Body:         renderAcme,                                         // func(ctx, *webhooks.Message) ([]byte, error)
    Events:       func(t string) bool { return acmeName(t) != "" },   // os outros não são enviados
    HeaderPrefix: "svix",                                             // svix-id, svix-timestamp, svix-signature também
}))
wh.CreateEndpoint(ctx, tenant, webhooks.EndpointInput{URL: u, Format: "acme"})
```

## API de gestão

`wh.Mount(app, "/webhooks", opts...)` serve, só para o tenant de quem chama (ids de outro tenant respondem 404):

| Rota | Permissão |
|------|-----------|
| `GET /event-types` (catálogo e a `public_key`, se houver) | `webhooks.read` |
| `GET /endpoints` · `POST /endpoints {"url", "description", "event_types"}` | `webhooks.read` · `webhooks.manage` |
| `GET` · `PATCH` · `DELETE /endpoints/:id` | `webhooks.read` · `webhooks.manage` |
| `POST /endpoints/:id/rotate-secret` · `/enable` · `/disable` · `/test` | `webhooks.manage` |
| `POST /endpoints/:id/recover {"since"}` (reenvia o que falhou desde a data) | `webhooks.manage` |
| `GET /messages?event_type=&since=&cursor=&limit=` · `GET /messages/:id` (com as entregas) | `webhooks.read` |
| `GET /messages/:id/attempts` · `POST /messages/:id/resend {"endpoint_id"}` | `webhooks.read` · `webhooks.manage` |

O segredo do endpoint (`whsec_…`) só vem em `POST /endpoints` e `rotate-secret`, com `Cache-Control: no-store`;
leituras nunca o mostram. As listas de mensagens vêm da mais nova para a mais velha, com cursor opaco `next`.

`Mount` exige `webhooks.TenantOf` (em nome de qual tenant quem chama age) e `webhooks.AuthorizeWith` (se tem
`webhooks.read` / `webhooks.manage`), e entra em pânico sem eles: o módulo não depende do identity, e nenhuma API
fica sem guarda. O `nitrogen install webhooks` gera os dois a partir do identity:

```go
wh.Mount(app, "/webhooks", webhooks.Use(id.Middleware()), // a sessão, se não valer para o app inteiro
    webhooks.TenantOf(func(c *nitro.Ctx) (string, error) {
        s, err := authz.From(c)
        if err != nil {
            return "", err
        }
        return s.TenantID, nil
    }),
    webhooks.AuthorizeWith(func(c *nitro.Ctx, perm string) error { return authz.Authorize(c, perm, nil) }),
)
```

Declare as permissões no catálogo do app: `authz.Resource("webhooks", "read", "manage")`. Sem identity, escreva
as duas funções com a sua autenticação; o exemplo mapeia tokens de API para tenants.

Tudo existe também em Go: `CreateEndpoint`, `Endpoints`, `UpdateEndpoint`, `DeleteEndpoint`, `RotateSecret`,
`EnableEndpoint`, `DisableEndpoint`, `SendTest`, `Messages`, `Message`, `Attempts`, `Resend`, `Recover`.

## Recebendo webhooks

```go
// Standard Webhooks (Svix, Clerk, Resend, outro app go-nitro…)
app.Post("/hooks/partner", handle, webhooks.VerifyStandard(os.Getenv("PARTNER_SECRET")))
// Ed25519 (v1a), com a chave pública do remetente
app.Post("/hooks/signed", handle, webhooks.VerifyStandardKey(os.Getenv("PARTNER_PUBLIC_KEY")))
// HMAC do corpo num cabeçalho (GitHub, Shopify…), hex ou base64
app.Post("/hooks/github", handle, webhooks.VerifyHMAC("X-Hub-Signature-256", "sha256=", secret,
    webhooks.ReplayHeader("X-GitHub-Delivery")))
```

Os middlewares leem o corpo cru (`MaxBody`, padrão 1 MiB → 413), comparam assinaturas em tempo constante,
recusam timestamp fora da `Tolerance` (padrão 5 min) com 401 `SIGNATURE_INVALID` e guardam cada id por duas
vezes a tolerância: repetição responde 409 `WEBHOOK_REPLAYED`. O id só é guardado depois de assinatura válida.
`AlsoSecrets` aceita o segredo anterior do remetente durante a rotação; `RememberIn(store)` compartilha a
memória entre réplicas (qualquer `webhooks.Store`, como o SQL). Sem o resto do módulo, `signature.Verify` /
`signature.VerifyEd25519` verificam um pedido em qualquer framework.

## Segredos e chaves

- Segredos de endpoint são `whsec_` + 24 bytes aleatórios, selados com AES-256-GCM (chave derivada do
  `WEBHOOKS_SECRET`, id do endpoint como dado associado); mostrados uma vez.
- **Rotação** (`rotate-secret`) devolve um segredo novo; por `WEBHOOKS_ROTATION_OVERLAP` (24 h) as entregas levam
  duas assinaturas, e o receptor troca sem perder mensagens.
- **Ed25519**: `signature.NewSigningKey()` devolve `whsk_…` (vai em `WEBHOOKS_SIGNING_KEY`) e `whpk_…` (publique;
  `wh.PublicKey()`, `GET /event-types`). Aí o receptor não guarda segredo capaz de forjar mensagens.
- Trocar o `WEBHOOKS_SECRET` torna os segredos guardados ilegíveis: nada é enviado (as entregas esperam, um erro
  vai para o log) até restaurá-lo ou rotacionar os endpoints.

## Ganchos, telemetria e manutenção

`webhooks.WithHooks(webhooks.Hooks{OnEvent: func(ctx, n webhooks.Notice)})` recebe `endpoint.created`,
`endpoint.updated`, `endpoint.deleted`, `endpoint.disabled` (com o motivo), `endpoint.enabled`, `secret.rotated`
e `message.failed`, depois do commit da transação. OpenTelemetry (via `adapters/otel`): span `webhooks.attempt`
por tentativa e as métricas `webhooks.attempts{result}`, `webhooks.attempt.latency_ms`,
`webhooks.queue.delay_ms`, `webhooks.deliveries.pending` e `webhooks.published{event_type}`. Logs levam ids e
status, nunca segredos, cargas, query string da URL nem a resposta do receptor. `Start` apaga mensagens antigas
a cada 10 minutos (`wh.Maintain(ctx)` roda uma passada).

## Testes

`webhookstest.New(t, cfg)` monta um `Kit` (store em memória, relógio falso, sem jitter, modo desenvolvimento);
`Kit.Notices` e `Kit.Last` mostram os eventos. `webhookstest.NewReceiver(t)` é um receptor HTTP com respostas
programadas (`Respond`, `Default`, `Delay`) que grava os pedidos e confere as assinaturas (`Verify`).
`wh.Flush(ctx)` envia tudo o que está vencido agora, e os testes não precisam de sleep.
`webhookstest.StoreSuite` confere um `Store` próprio.

## Checklist de segurança (OWASP)

Cada item das recomendações da OWASP para
[webhooks](https://cheatsheetseries.owasp.org/cheatsheets/Webhook_Security_Cheat_Sheet.html) e
[prevenção de SSRF](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html),
com o teste que o cobre (`webhooks/`, salvo indicação).

| Ameaça | Defesa | Coberto por |
|--------|--------|-------------|
| SSRF para rede interna e metadados da nuvem | O endereço **resolvido** é verificado na conexão, a cada tentativa: loopback, RFC 1918, link-local, CGNAT, multicast, ULA, IPv4 mapeado, NAT64, 6to4, Teredo, faixas de documentação; só HTTPS fora de desenvolvimento; sem redirecionamentos; sem proxy vindo do ambiente | `safehttp: TestIsPublic`, `FuzzIsPublic`, `TestClientRefusesPrivateAddresses`, `TestDNSRebinding`, `TestClientDoesNotFollowRedirects`, `TestClientRefusesPlainHTTP`, `TestClientIgnoresProxyEnvironment` |
| URLs de endpoint malformadas ou hostis | Parsing estrito, sem userinfo, fragmento ou caracteres de controle; IPv4 em forma não canônica (`127.1`, `0x7f.0.0.1`, `0177.0.0.1`) recusado; tentativa bloqueada não registra o endereço resolvido | `safehttp: TestValidateURL`, `FuzzValidateURL`; `TestEndpointValidation` |
| Entregas forjadas ou repetidas | HMAC sobre `id.timestamp.corpo` (vetores da Standard Webhooks), timestamp por tentativa; na entrada, tolerância e memória de ids | `signature: TestSpecVector`, `TestVerifyFailures`, `FuzzVerify`; `TestSignatureHeaderVerifiesWithSpecLibrary`, `TestVerifyStandard`, `TestVerifyStandardEndToEnd` |
| Receptor com segredo capaz de forjar | Ed25519 (`v1a`) opcional | `signature: TestEd25519`, `FuzzVerifyEd25519`; `TestEd25519EndToEnd` |
| Vazamento de segredo | Selado em repouso, preso ao endpoint; mostrado uma vez com `no-store`; nunca em logs; rotação com sobreposição | `TestSealer`, `TestManagementAPI`, `TestLogsCarryNoSecretsOrBodies`, `TestSecretRotation`, `TestWrongMasterSecretSendsNothing` |
| Acesso entre tenants (IDOR) | Toda rota filtra pelo tenant de quem chama; matriz rota × papel × tenant | `TestManagementAPIMatrix`, `TestMountWithoutIdentity`, `TestMountRequiresAuth`; `examples/modules/webhooks` |
| Entrega dupla entre réplicas | Lease por `UPDATE` condicional; N dispatchers no mesmo store | `TestConcurrentDispatchers`, `sqlstore: TestDispatchersOnPostgres`, `StoreSuite/ClaimConcurrently` |
| Mensagem perdida em rollback ou queda | Outbox na transação do app; lease vencido volta a ser reservável | `TestPublishFollowsTheAppTransaction`, `sqlstore: TestOutboxRollback`, `StoreSuite/Claim` |
| Receptor lento ou com resposta enorme | Timeout, leitura limitada, breaker, `Retry-After` respeitado com teto | `TestResponseIsBounded`, `TestResponseRules`, `TestBreaker`, `TestParseRetryAfter` |
| Publicador abusivo | Limite de carga, de endpoints por tenant, só tipos declarados | `TestPublishValidation`, `TestEndpointValidation`, `TestIdempotencyAndFanOut` |
| Receptor morto | Desativado depois de `DisableAfter` de falhas ou com 410; `message.failed` | `TestAutoDisable`, `TestResponseRules`, `TestSchedule` |
| Injeção de cabeçalho | Cabeçalhos fixos; descrição e URL validadas | `TestEndpointValidation`, `safehttp: TestValidateURL` |
| Armazenamento sem limite | Retenção de mensagens, tentativas e ids guardados | `TestRetention`, `StoreSuite/DeleteAndPurge`, `StoreSuite/Remember` |
| SSRF e isolamento de tenant num app com os quatro módulos | Toda entrada e entrega verificada de ponta a ponta, em SQLite e Postgres | `examples/apps/saas: TestSSRFEntryPoints`, `TestSSRFDelivery`, `TestAuthorizationMatrix`, `TestBillingEventsReachOnlyTheirOwner`, `TestSlowAndHugeReceivers` |
