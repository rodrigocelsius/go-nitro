# S4 — Revisão, correções e relatório

- [x] Revisão adversarial do código dos quatro módulos (`/security-review` e leitura manual guiada pelo modelo de ameaças), com foco em autorização, criptografia, concorrência e validação de entrada.
- [x] Correção de todos os achados críticos e altos (cada um com teste de regressão); médios e baixos corrigidos ou aceitos com justificativa.
- [x] Checklists dos guias (ASVS no identity, OWASP Webhook no webhooks, equivalentes em notify e billing) revisados e apontando para os testes.
- [x] Relatório `docs/security/2027-…-modulos.md`: escopo, metodologia, achados (severidade, status, commit), riscos aceitos.
- [x] Notas de segurança no CHANGELOG e no `SECURITY.md` (como reportar, versões suportadas).

## Notas

- Revisão manual guiada pelo modelo de ameaças (o `/security-review` cobre só diffs pendentes; a revisão foi
  feita sobre o código inteiro): selagem (notify, identity), JWT (lista fixa de algoritmos, um algoritmo por
  emissor), comparações de MAC e tokens (tempo constante), API keys (só permissões de quem cria, com sudo),
  convites (e-mail igual e verificado), concessão e remoção de papéis (`Covers`), webhooks de entrada
  (tolerância, replay, limite de corpo).
- Achado **F12** (P2): dois donos removendo o papel de dono um do outro ao mesmo tempo deixavam a organização
  sem dono (também no SQLite). Corrigido: a checagem e a mudança rodam numa transação que segura a organização
  (`withOrgLocked`); teste `identity/sqlstore: TestRaceLastOwner` (memória, SQLite, Postgres). As corridas do
  identity rodam também no `MemoryStore`.
- Reforço: os dados selados de tipos `Sensitive()` usam `notification:` + id como dado associado.
- Não há achados críticos nem altos em aberto; os riscos aceitos (A1–A7) estão no relatório com a justificativa.
- Checklists: identity (ASVS) e webhooks (OWASP) ganharam as linhas das suítes S2/S3; notify e billing, a
  lista dos testes na seção "Security".
- Relatório: [`docs/security/2026-12-modules.md`](../../security/2026-12-modules.md) (escopo, metodologia,
  achados F1–F12 com severidade, status e commit, ferramentas, riscos aceitos). `SECURITY.md`: módulos no
  escopo, links, Go ≥ 1.26.11 e o básico de produção.

## Conclusão

- Status: ✅
- Commit: `c8187ed`
