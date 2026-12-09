# N1 — Núcleo

- [x] `Define`/`Type`/`Category`/`Channels`/`Required`/`Sample`: catálogo validado no boot (templates existentes, compilando, campos presentes nos dados de exemplo).
- [x] Templates por canal e idioma com fallback (`pt-BR` → `pt` → `en`); `html/template` para HTML, `text/template` para texto; funções seguras (`money`, `date`, `url`).
- [x] `Send` com `Key`, `SendAt`, `Tenant`, `Locale`, `Channels`; grava notificação + entregas na transação do app.
- [x] Dispatcher com lease, retry com jitter, erro permanente, `Start`/`Stop`.
- [x] Canais `mail` (`notify/mail`: SMTP portado do identity + `List-Unsubscribe`, multipart, `Message-ID`), `inapp`, `log`.
- [x] `MemoryStore` com transação; `notifytest` (canais falsos, relógio).
- [x] Testes: catálogo inválido falha no boot, escape de HTML, CRLF no assunto recusado, idempotência, concorrência sem duplicar.

Notas: `Channels` do `Send` virou `Via(...)` (não colide com a opção `Channels` do `Type`). Além de `url`, os
templates têm `{{.Link "/caminho" .Data.ID}}` (junta `AppURL` e escapa as partes). `money`/`date` seguem o idioma
renderizado, não o diretório do arquivo: cada template é compilado em duas variantes (ponto e vírgula decimal).
Templates rodam com `missingkey=error` e o `Sample` em todos os idiomas no boot; os dados do `Send` são decodificados
no tipo do `Sample` (dado incompatível é recusado no `Send`). O assunto é reduzido a uma linha na renderização e
`notify/mail` recusa CR/LF/controle em qualquer cabeçalho (fuzz `FuzzRenderHeaders`). O in-app devido na hora é
gravado no feed dentro da transação do `Send` e publicado no hub após o commit; o in-app com `SendAt` passa pelo
dispatcher. Já entram aqui, por serem usados pelo dispatcher: preferências (tipos `Required` ignoram opt-out de
e-mail/in-app), limite por destinatário (`CountSent`), digest (`FoldDigest`, itens em ordem de criação) e o token de
descadastro (HMAC, verificação exposta; a rota vem na N2). O servidor SMTP falso foi para `notifytest`
(`NewSMTPServer`, `ParseMail`), com 550 para destinatários `bounce*` (erro permanente).

## Conclusão

- Status: ✅
- Commit: (este commit)
