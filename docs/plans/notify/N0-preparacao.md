# N0 — Preparação

- [x] `notify/go.mod` (`github.com/rodrigocelsius/go-nitro/notify/v2`), replaces locais, requires em `v2.3.0`; CI encontra o módulo.
- [x] `notify/ADR.md` com D1–D7.
- [x] Contratos: `Store`, `Channel`, `Resolver`, `Config` (`NOTIFY_SECRET`, limites, retenção), `Hooks`.
- [x] `CHANGELOG.md`.

Notas: requires internos seguem o lockstep atual (`v2.4.0`, não `v2.3.0`); por ora o núcleo não importa nenhum
módulo (o `go.mod` só tem os `replace`). `Permanent(err)`/`IsPermanent` no lugar de um método `Permanent` na
interface `Channel`: qualquer canal marca o erro sem precisar de tipo próprio. O contrato do `Store` já traz feed,
preferências, digest (`FoldDigest`/`DigestDue`, coluna `folded_into`), limite (`CountSent`), alvos de chat e a
listagem do admin, para N2/N3; dispositivos (N4) entram com os canais de push.

## Conclusão

- Status: ✅
- Commit: (este commit)
