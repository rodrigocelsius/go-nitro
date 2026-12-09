// Package notify sends notifications to users by e-mail, in-app feed, chat,
// SMS and push, honoring their preferences, with durable retries,
// idempotency, delays and digests.
//
//	var Types = notify.Define(templates,
//	    notify.Type("invoice.paid", notify.Category("billing"), notify.Channels(notify.Mail, notify.InApp)),
//	)
//	n, _ := notify.New(cfg.Notify, notify.WithTypes(Types), notify.WithStore(store), notify.WithMail(sender))
//	go n.Start(ctx)
//	_, err := n.Send(ctx, "invoice.paid", notify.To(accountID), data, notify.Key(inv.ID))
//
// Templates live in the app's code (embed.FS), per channel and locale, and
// are checked at boot. See docs/guide/notify.md.
package notify
