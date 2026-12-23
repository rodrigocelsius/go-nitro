package webhooks

import nitrowh "github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"

// Events is the catalog of event types the app publishes (dotted lower
// case). Publish refuses a type not declared here; the example payload is
// shown by GET /webhooks/event-types.
var Events = nitrowh.Define(
	nitrowh.Event("example.created", "An example was created", map[string]any{"id": "ex_1"}),
	// With identity, account events can be forwarded from its hooks:
	// identity.WithHooks(identity.Hooks{OnEvent: func(ctx context.Context, e identity.Event) {
	//     if e.Type == identity.EventRegistered { _, _ = wh.Publish(ctx, e.TenantID, "account.created", …) }
	// }})
	// after declaring nitrowh.Event("account.created", "An account was created", nil) here.
	// billing's events (internal/billing publishes them to the owner).
	nitrowh.Event("invoice.finalized", "An invoice was issued", map[string]any{"invoice": map[string]any{"id": "inv_1", "total": 4900}}),
	nitrowh.Event("invoice.paid", "An invoice was paid", map[string]any{"invoice": map[string]any{"id": "inv_1", "total": 4900}}),
	nitrowh.Event("invoice.payment_failed", "A payment attempt failed", map[string]any{"invoice": map[string]any{"id": "inv_1"}, "final": false}),
	nitrowh.Event("subscription.created", "A subscription started", map[string]any{"subscription": map[string]any{"plan": "pro"}}),
	nitrowh.Event("subscription.changed", "A subscription changed", map[string]any{"subscription": map[string]any{"plan": "pro"}}),
	nitrowh.Event("subscription.canceled", "A subscription ended", map[string]any{"subscription": map[string]any{"plan": "pro"}}),
)
