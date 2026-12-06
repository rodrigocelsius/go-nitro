# W1 — Núcleo

## Assinatura (`webhooks/signature`)

- [ ] `Sign(secret, id, ts, body)` → `v1,<base64>`; `Verify(secrets, headers, body, tolerance, now)` aceitando várias assinaturas no cabeçalho; segredo `whsec_` (base64) e bruto.
- [ ] Vetores oficiais da spec; comparação em tempo constante; fuzz de `Verify`.

## Cliente anti-SSRF (`webhooks/safehttp`)

- [ ] `safehttp.Client(opts)`: `Dialer.Control` verifica o IP resolvido (todas as faixas da seção 6 do plano), sem redirecionamentos, timeouts, leitura limitada, `AllowPrivate`/`AllowHTTP` só em desenvolvimento/testes.
- [ ] `safehttp.ValidateURL(raw)`: esquema, host, sem userinfo, porta válida, sem CR/LF — usado no cadastro.
- [ ] Testes por faixa (IPv4, IPv6, IPv4 mapeado, NAT64, 6to4, Teredo), resolvedor falso (DNS rebinding), redirect para IP interno.

## Publicação e entrega

- [ ] `Define`/`Event` (catálogo validado no boot), `New`, `Publish(ctx, tenant, type, payload, Key(k))` com idempotência por tenant e fan-out para endpoints ativos inscritos.
- [ ] `MemoryStore` com transação (undo log, como o identity) e lease por compare-and-set.
- [ ] Dispatcher: workers, reserva com lease, envio assinado, gravação da tentativa, schedule + jitter, `Retry-After`, 410, 3xx, timeout, circuit breaker por endpoint, `Start`/`Stop` com drenagem.
- [ ] `webhookstest`: endpoint falso programável, relógio falso, captura de entregas.
- [ ] Testes: entrega feliz, cada regra de resposta, schedule com relógio falso, idempotência, 8 workers × 1 000 entregas sem duplicar.

## Conclusão

- Status: ⬜
- Commit: —
