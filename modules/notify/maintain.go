package notify

import (
	"context"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// maintain deletes old notifications and feed items (Config.Retention) and
// reports the pending gauge. Every replica may run it.
func (n *Notify) maintain(ctx context.Context) {
	purge := time.NewTicker(10 * time.Minute)
	defer purge.Stop()
	gauge := time.NewTicker(30 * time.Second)
	defer gauge.Stop()
	for {
		if _, err := n.Maintain(ctx); err != nil && ctx.Err() == nil {
			n.log.Error("notify: maintenance", "err", err)
		}
	wait:
		select {
		case <-ctx.Done():
			return
		case <-gauge.C:
			if p, err := n.store.Pending(ctx); err == nil {
				domain.DefaultMeter().Gauge("notify.deliveries.pending").Set(float64(p))
			}
			domain.DefaultMeter().Gauge("notify.streams").Set(float64(n.hub.streams()))
			goto wait
		case <-purge.C:
		}
	}
}

// Maintain runs one retention pass and returns how many notifications and
// feed items it deleted.
func (n *Notify) Maintain(ctx context.Context) (int, error) {
	return n.store.Purge(ctx, n.now().UTC().Add(-n.cfg.Retention))
}
