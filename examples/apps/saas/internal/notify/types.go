package notify

import (
	"embed"

	nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

// templates holds one directory per type, a file per channel part
// (mail.subject.txt, mail.txt, mail.html, inapp.txt, sms.txt, push.txt…)
// and subdirectories per locale (pt/, pt-BR/) overriding any of them.
//
//go:embed templates
var templates embed.FS

// Types is the catalog of notifications the app sends. Templates are
// checked against each Sample at boot. Send refuses a type not declared.
var Types = nitronotify.Define(templates,
	nitronotify.Type("example.created", nitronotify.Channels(nitronotify.Mail, nitronotify.InApp),
		nitronotify.Sample(map[string]any{"id": "ex_1", "name": "First"})),
	// identity's e-mails (verification, password reset, security notices):
	// required, so preferences and unsubscribe links never stop them;
	// sensitive, so their links are sealed at rest.
	nitronotify.Type("auth.message", nitronotify.Category("account"), nitronotify.Channels(nitronotify.Mail),
		nitronotify.Required(), nitronotify.Sensitive(),
		nitronotify.Sample(AuthMessage{Kind: "verify_email", Subject: "Verify", Text: "Open the link"})),
	// billing's e-mails (internal/billing forwards its events).
	nitronotify.Type("billing.invoice", nitronotify.Category("billing"), nitronotify.Channels(nitronotify.Mail),
		nitronotify.Sample(map[string]any{"invoice": map[string]any{"number": "INV-2026-000001", "total": 4900, "currency": "BRL"}})),
	nitronotify.Type("billing.payment_failed", nitronotify.Category("billing"), nitronotify.Channels(nitronotify.Mail), nitronotify.Required(),
		nitronotify.Sample(map[string]any{"invoice": map[string]any{"number": "INV-2026-000001", "total": 4900, "currency": "BRL", "last_error": "card declined"}, "final": false})),
	nitronotify.Type("billing.trial_ending", nitronotify.Category("billing"), nitronotify.Channels(nitronotify.Mail),
		nitronotify.Sample(map[string]any{"subscription": map[string]any{"plan": "pro"}, "trial_end": "2026-01-15T00:00:00Z"})),
	// nitrogen:types — make:notification adds types above this line
)
