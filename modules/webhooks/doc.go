// Package webhooks delivers signed webhooks to the endpoints each tenant
// registers, and verifies webhooks the app receives.
//
//	var Events = webhooks.Define(
//	    webhooks.Event("invoice.paid", "An invoice was paid", Invoice{}),
//	)
//	wh, _ := webhooks.New(cfg.Webhooks, webhooks.WithCatalog(Events))
//	wh.Mount(app, "/webhooks") // tenant API: endpoints, messages, attempts
//	go wh.Start(ctx)           // dispatcher
//
//	// in a use case, in the same transaction as the business change
//	_, err := wh.Publish(ctx, tenantID, "invoice.paid", inv, webhooks.Key(inv.ID))
//
// Messages follow Standard Webhooks (webhook-id, webhook-timestamp,
// webhook-signature with HMAC-SHA256 "v1"). Delivery retries on a schedule
// (immediately, 5s, 5m, 30m, 2h, 5h, 10h, 10h, with jitter), honors
// Retry-After, treats 3xx as failure, disables an endpoint on 410 or after
// days of failures, and never connects to private addresses (safehttp).
// Endpoint secrets are shown once and sealed at rest. See
// docs/guide/webhooks.md.
package webhooks
