package webhooks

import (
	"context"
	"time"
)

// maintainEvery is how often the maintenance loop runs.
const maintainEvery = 10 * time.Minute

// maintain deletes old messages and attempts (Config.Retention) and expired
// inbound ids. Every replica may run it: the deletes are idempotent.
func (w *Webhooks) maintain(ctx context.Context) {
	t := time.NewTicker(maintainEvery)
	defer t.Stop()
	for {
		if _, err := w.Maintain(ctx); err != nil && ctx.Err() == nil {
			w.log.Error("webhooks: maintenance", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Maintain runs one maintenance pass and returns how many messages it
// deleted. Start runs it every 10 minutes.
func (w *Webhooks) Maintain(ctx context.Context) (int, error) {
	now := w.now().UTC()
	return w.store.Purge(ctx, now.Add(-w.cfg.Retention), now)
}
