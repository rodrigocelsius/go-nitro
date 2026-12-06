# N1 — Núcleo

- [ ] `Define`/`Type`/`Category`/`Channels`/`Required`/`Sample`: catálogo validado no boot (templates existentes, compilando, campos presentes nos dados de exemplo).
- [ ] Templates por canal e idioma com fallback (`pt-BR` → `pt` → `en`); `html/template` para HTML, `text/template` para texto; funções seguras (`money`, `date`, `url`).
- [ ] `Send` com `Key`, `SendAt`, `Tenant`, `Locale`, `Channels`; grava notificação + entregas na transação do app.
- [ ] Dispatcher com lease, retry com jitter, erro permanente, `Start`/`Stop`.
- [ ] Canais `mail` (`notify/mail`: SMTP portado do identity + `List-Unsubscribe`, multipart, `Message-ID`), `inapp`, `log`.
- [ ] `MemoryStore` com transação; `notifytest` (canais falsos, relógio).
- [ ] Testes: catálogo inválido falha no boot, escape de HTML, CRLF no assunto recusado, idempotência, concorrência sem duplicar.

## Conclusão

- Status: ⬜
- Commit: —
