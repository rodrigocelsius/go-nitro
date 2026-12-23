//go:build !nitro_noamqp

package nitro

import (
	"context"
	"testing"
	"time"
)

func TestQueueFromEnv_UnreachableRabbitFallsBack(t *testing.T) {
	t.Setenv("RABBITMQ_URL", "amqp://guest:guest@127.0.0.1:1/") // nothing listens on port 1
	q := QueueFromEnv()
	if q.Primary() == nil {
		t.Fatal("with RABBITMQ_URL the primary must be the broker")
	}
	got := make(chan struct{}, 1)
	_ = q.Subscribe("orders", func(context.Context, *QueueMessage) error { got <- struct{}{}; return nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = q.Start(ctx)
	defer q.Stop()

	if err := q.Publish(ctx, "orders", "o-1"); err != nil {
		t.Fatalf("publish with broker down must fall back: %v", err)
	}
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("fallback did not deliver locally")
	}
	// No local subscriber: buffered for the broker.
	if err := q.Publish(ctx, "audit", 1); err != nil || q.Buffered() != 1 {
		t.Fatalf("err=%v buffered=%d", err, q.Buffered())
	}
}
