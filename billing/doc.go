// Package billing charges an app's customers: a catalog of plans with
// features and limits (entitlements), monthly and yearly subscriptions
// with trials and proration, idempotent metered usage, coupons, credits,
// numbered invoices, automatic collection with dunning and spend limits,
// and payment providers (manual, Stripe, Asaas, Mercado Pago) behind one
// interface. It runs inside the app (a library, not a service) and owns
// its tables (bil_*).
//
//	var Plans = billing.Define(
//	    billing.Plan("free", billing.Features("projects"), billing.Limits{"projects": 3}),
//	    billing.Plan("pro", billing.Monthly("BRL", 49_00), billing.Yearly("BRL", 490_00),
//	        billing.Trial(14*24*time.Hour), billing.Features("projects", "api"),
//	        billing.Metered("api_calls", "call", billing.PerUnit(1_000), billing.Included(100_000))),
//	)
//	b, _ := billing.New(cfg.Billing, billing.WithPlans(Plans), billing.WithStore(store), billing.WithProvider(p))
//	go b.Start(ctx)
//	_, err := b.Subscribe(ctx, tenantID, "pro", billing.Month)
//
// Money is int64 in minor units; usage in milli-units. See
// docs/guide/billing.md and ADR.md.
package billing
