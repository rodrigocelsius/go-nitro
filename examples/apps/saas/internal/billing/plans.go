package billing

import nitrobilling "github.com/rodrigocelsius/go-nitro/modules/billing/v3"

// Plans is the catalog, checked at boot. Prices are in minor units (49_00
// is R$ 49,00); a plan's price changing creates a new price, and current
// subscriptions keep theirs until they change plan.
var Plans = nitrobilling.Define(
	nitrobilling.Plan("free", nitrobilling.Default(), nitrobilling.Limits{"projects": 1}),
	nitrobilling.Plan("pro",
		nitrobilling.Monthly("BRL", 49_00), nitrobilling.Yearly("BRL", 490_00), nitrobilling.Trial(14),
		nitrobilling.Features("export"), nitrobilling.Limits{"projects": -1},
		// b.RecordUsage(ctx, owner, "api_calls", 1_000, key) counts one call.
		nitrobilling.Metered("api_calls", "call", nitrobilling.PerUnit("BRL", 1_000), nitrobilling.Included(10_000)),
	),
)
