# S2 — Suítes de ataque

Testes de ponta a ponta sobre um app de exemplo com os quatro módulos (memória, SQLite e Postgres).

- [ ] **Autorização/IDOR:** matriz gerada de todas as rotas (`nitrogen routes`) × papéis × tenants × anônimo; toda resposta conferida contra a política esperada; ids de outro tenant sempre 404.
- [ ] **SSRF:** endpoints de webhook, alvos de chat, Web Push e URLs de retorno de checkout contra a lista completa de faixas (IPv4 decimal/octal/hex, IPv6 e formas abreviadas, IPv4 mapeado, NAT64, 6to4, Teredo, `0.0.0.0`, `[::]`, metadados 169.254.169.254 e `fd00:ec2::254`), DNS rebinding com resolvedor controlado, redirecionamentos, userinfo (`http://a@127.0.0.1`), portas.
- [ ] **Replay e falsificação:** webhooks de entrada (Standard Webhooks, HMAC), webhooks de cada provedor de pagamento (assinatura inválida, antiga, repetida, valor/moeda divergente, evento de outra conta), tokens do identity e de descadastro.
- [ ] **Injeção:** XSS em feed, e-mail e fatura HTML; CRLF em cabeçalhos de e-mail e HTTP; JSON malformado/profundo; campos extras (mass assignment) nas rotas de gestão.
- [ ] **Lógica de negócio:** troca de plano ida-e-volta para ganhar crédito, cupom além do limite, uso negativo ou enorme, cancelamento e retomada no limite do período, entitlement depois de `suspended`, assinatura de outro dono.
- [ ] **Abuso/DoS:** limites de corpo, de paginação, de SSE, de endpoints por tenant, de envio por destinatário, de tentativas de login/MFA/cupom; respostas lentas e enormes nos destinos.
- [ ] **Integrações:** e-mail de reset do identity entregue pelo notify não vaza token em log; evento de billing para webhook não leva dados de outro tenant; desativação de conta no identity corta feed/SSE.

## Conclusão

- Status: ⬜
- Commit: —
