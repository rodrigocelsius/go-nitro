# Desempenho

**Idioma:** [Português](performance.md) · [English](../../guide/performance.md)

Reproduza com `benchmarks/run.sh` ([`benchmarks/README.md`](../../../benchmarks/README.md)); no processo:
`go test -bench Perf -benchmem ./adapters/fasthttp`.

- **O núcleo é da classe do Fiber.** Sem request id e headers de segurança (`DisableRequestID`,
  `Security.DisableHeaders`), uma requisição custa ~265 ns e 0 alocações no processo.
- **Os padrões têm custo.** Os 8 headers de segurança custam ~0,4 µs por requisição, e o request id ~0,1 µs. Mantenha-os
  em produção.
- **Log de acesso:** é síncrono por padrão (um `write` por requisição). Com muito tráfego, use
  `LoggerConfig{Async: true}`, que grava em lotes; `nitroadapter.LoggerDropped()` conta as linhas descartadas.
- **O bind de JSON** só faz a segunda leitura, de presença, quando o tipo tem tags `default:`.
- Nunca guarde o `*nitro.Ctx` depois do handler: ele volta para o pool (`c.Detach()` para trabalho assíncrono).
