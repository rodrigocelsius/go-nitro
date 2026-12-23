package webhooks

import (
	"context"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// Intervals of the maintenance loop.
const (
	maintainEvery = 10 * time.Minute
	gaugeEvery    = 30 * time.Second
)

// maintain deletes old messages and attempts (Config.Retention) and expired
// inbound ids, and reports the pending deliveries gauge. Every replica may
// run it: the deletes are idempotent. Expired leases need no sweep: a
// delivery whose lease ran out is claimable again.
func (w *Webhooks) maintain(ctx context.Context) {
	purge := time.NewTicker(maintainEvery)
	defer purge.Stop()
	gauge := time.NewTicker(gaugeEvery)
	defer gauge.Stop()
	w.reportPending(ctx)
	for {
		if _, err := w.Maintain(ctx); err != nil && ctx.Err() == nil {
			w.log.Error("webhooks: maintenance", "err", err)
		}
	wait:
		select {
		case <-ctx.Done():
			return
		case <-gauge.C:
			w.reportPending(ctx)
			goto wait
		case <-purge.C:
		}
	}
}

func (w *Webhooks) reportPending(ctx context.Context) {
	if n, err := w.store.Pending(ctx); err == nil {
		domain.DefaultMeter().Gauge("webhooks.deliveries.pending").Set(float64(n))
	}
}

// Maintain runs one maintenance pass and returns how many messages it
// deleted. Start runs it every 10 minutes.
func (w *Webhooks) Maintain(ctx context.Context) (int, error) {
	now := w.now().UTC()
	n, err := w.store.Purge(ctx, now.Add(-w.cfg.Retention), now)
	if n > 0 {
		w.log.Info("webhooks: retention", "messages_deleted", n)
	}
	return n, err
}
