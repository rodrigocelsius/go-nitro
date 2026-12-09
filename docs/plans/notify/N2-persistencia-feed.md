# N2 — Persistência, feed e preferências

- [x] `notify/sqlstore` (BLinq, `ntf_*`, migrations Postgres/SQLite, `Migrate`), `StoreSuite` em memória/SQLite/Postgres.
- [x] Feed: `Mount` com as rotas da seção 5.3 (paginação por cursor, contador, ler/ler tudo/arquivar), filtrado por destinatário e tenant.
- [x] SSE `GET /stream` (hub em processo, limite de conexões por usuário, heartbeat); Redis pub/sub opcional.
- [x] Preferências por categoria × canal; `Required`; descadastro por token HMAC + um-clique (RFC 8058).
- [x] Digest (janela por tipo) e atraso (`SendAt`); limite por destinatário por canal externo.
- [x] Retenção do feed e das entregas; OTEL (entregas por canal/resultado, atraso da fila).

Notas: o `StoreSuite` roda no `MemoryStore`, no SQLite e no Postgres; mais 4 dispatchers sobre um Postgres, sem
duplicar. A chave de digest virou hash (o Postgres recusa `\x00` em TEXT) e o `DigestDue` ignora entregas já em
envio. O `Purge` preserva notificações com entrega pendente. O descadastro tem `GET` que só pergunta (scanners de
e-mail abrem links) e `POST` que executa (formulário e um-clique da RFC 8058). O token leva versão, e a página tem
CSP e escapa o que reflete. O caminho do link segue o prefixo do `Mount`. O SSE conta o limite no handler (429) e se
inscreve dentro do stream, para um stream que nunca começa não ocupar vaga. Termina por tempo de vida, por
heartbeat falho ou por `CloseStreams()`, já que o framework não tem gancho antes do shutdown e o servidor espera as
conexões abertas.

Durante os testes apareceu um bug do framework: o access log padrão, o `ETagMiddleware` e o
`CompressMiddleware` chamavam `Response.Body()`, que drena o stream, e nenhum SSE de app com os padrões saía
antes do handler terminar. Corrigido em `adapters/fasthttp`, com teste de regressão. O relay é uma interface
(`notify.Relay`), e a implementação Redis fica no submódulo `notify/redisrelay`, para o núcleo não depender de
Redis.

## Conclusão

- Status: ✅
- Commit: (este commit)
