# W1 — Núcleo

## Assinatura (`webhooks/signature`)

- [x] `Sign(secret, id, ts, body)` → `v1,<base64>`; `Verify(secrets, headers, body, tolerance, now)` aceitando várias assinaturas no cabeçalho; segredo `whsec_` (base64) e bruto.
- [x] Vetores oficiais da spec; comparação em tempo constante; fuzz de `Verify`.

## Cliente anti-SSRF (`webhooks/safehttp`)

- [x] `safehttp.Client(opts)`: `Dialer.Control` verifica o IP resolvido (todas as faixas da seção 6 do plano), sem redirecionamentos, timeouts, leitura limitada, `AllowPrivate`/`AllowHTTP` só em desenvolvimento/testes.
- [x] `safehttp.ValidateURL(raw)`: esquema, host, sem userinfo, porta válida, sem CR/LF — usado no cadastro.
- [x] Testes por faixa (IPv4, IPv6, IPv4 mapeado, NAT64, 6to4, Teredo), resolvedor falso (DNS rebinding), redirect para IP interno.

## Publicação e entrega

- [x] `Define`/`Event` (catálogo validado no boot), `New`, `Publish(ctx, tenant, type, payload, Key(k))` com idempotência por tenant e fan-out para endpoints ativos inscritos.
- [x] `MemoryStore` com transação (undo log, como o identity) e lease por compare-and-set.
- [x] Dispatcher: workers, reserva com lease, envio assinado, gravação da tentativa, schedule + jitter, `Retry-After`, 410, 3xx, timeout, circuit breaker por endpoint, `Start`/`Stop` com drenagem.
- [x] `webhookstest`: endpoint falso programável, relógio falso, captura de entregas.
- [x] Testes: entrega feliz, cada regra de resposta, schedule com relógio falso, idempotência, 8 workers × 1 000 entregas sem duplicar.

Notas: o lease vai por `ClaimDeliveries`/`FinishDelivery` com dono (`ErrLeaseLost` se outro assumiu); cada worker
reserva uma entrega por vez, para o lease não correr enquanto espera fila. `Flush` entrega o que venceu sem
`Start` (testes, cron). O `MemoryStore` também desfaz as escritas se a transação do app (outro `Transactor`)
fizer rollback — o outbox vale até em memória. Segredos já nascem selados (AES-256-GCM, HKDF, id do endpoint como
AAD), porque a assinatura precisa deles; a rotação e a desativação automática por `DisableAfter` também estão no
código e são testadas na W2. Saúde do endpoint por métodos dedicados (`SetEndpointFailing`, `DisableEndpoint`
condicional), para o dispatcher não sobrescrever uma edição do tenant. Concorrência: 8 dispatchers × 4 workers
sobre o mesmo store, 1 000 mensagens, cada uma entregue exatamente uma vez. `safehttp`: todas as faixas
especiais da IANA mais NAT64/6to4/Teredo/SRv6, `Control` no dial (testado com DNS falso que muda para loopback),
sem redirecionamento, ignora `HTTPS_PROXY` do ambiente, nomes sem ponto e `localhost` recusados no cadastro.

## Conclusão

- Status: ✅
- Commit: (este commit)
