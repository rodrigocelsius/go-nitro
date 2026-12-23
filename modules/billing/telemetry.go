package billing

import (
	"context"

	nitrodomain "github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// Metrics (through the domain facade, exported by the app's OpenTelemetry):
//
//	billing.invoices.issued{currency}       invoices issued
//	billing.charges{result}                 collection attempts: paid, pending, failed, suspended, error
//	billing.revenue{currency}               paid totals, in minor units
//	billing.round.duration_ms               how long a round took
//
// Spans: billing.round, billing.collect. Attributes carry ids and numbers,
// never names, e-mails or provider secrets.
func countAfterCommit(ctx context.Context, name string, v int64, attrs ...string) {
	nitrodomain.AfterCommit(ctx, func(context.Context) {
		nitrodomain.DefaultMeter().Counter(name).Add(v, attrs...)
	})
}

func span(ctx context.Context, name string) (context.Context, nitrodomain.Span) {
	return nitrodomain.DefaultTracer().Start(ctx, "billing."+name)
}
