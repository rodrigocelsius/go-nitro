package nitro

import (
	"context"

	"github.com/rodrigocelsius/go-nitro/core/v3/queue"
)

// Queue is the messaging abstraction (in-memory, RabbitMQ, NATS or Kafka).
type Queue = queue.Queue

// QueueMessage is a dequeued message.
type QueueMessage = queue.Message

// QueueHandler processes a queue message.
type QueueHandler = queue.Handler

// QueueStats holds best-effort queue counters.
type QueueStats = queue.Stats

// QueueConfig configures the in-memory queue.
type QueueConfig = queue.Config

// PublishOption configures PublishWithOptions.
type PublishOption = queue.PublishOption

// MetaPublisher publishes with metadata.
type MetaPublisher = queue.MetaPublisher

// RouteSubscriber binds a queue to a routing key (topic brokers).
type RouteSubscriber = queue.RouteSubscriber

// WithQueueMetadata attaches metadata on publish.
func WithQueueMetadata(meta map[string]string) PublishOption {
	return queue.WithMetadata(meta)
}

// WithTenantID sets metadata tenant_id.
func WithTenantID(tenantID string) PublishOption {
	return queue.WithTenantID(tenantID)
}

// WithQueueMaxRetry sets max retry on publish.
func WithQueueMaxRetry(n int) PublishOption {
	return queue.WithMaxRetry(n)
}

// NewInternalQueue creates an in-process channel queue.
func NewInternalQueue(cfg ...QueueConfig) Queue {
	c := queue.DefaultConfig()
	if len(cfg) > 0 {
		c = cfg[0]
	}
	return queue.NewInternal(c)
}

// Publish is a convenience for q.Publish.
func Publish(ctx context.Context, q Queue, key string, payload any) error {
	return q.Publish(ctx, key, payload)
}

// PublishWithOptions publishes when q implements MetaPublisher; otherwise falls back to Publish.
func PublishWithOptions(ctx context.Context, q Queue, key string, payload any, opts ...PublishOption) error {
	if mp, ok := q.(MetaPublisher); ok {
		return mp.PublishWithOptions(ctx, key, payload, opts...)
	}
	return q.Publish(ctx, key, payload)
}

// Subscribe registers a handler.
func Subscribe(q Queue, name string, h QueueHandler) error {
	return q.Subscribe(name, h)
}

// SubscribeRoute binds queue to routingKey when supported.
func SubscribeRoute(q Queue, name, routingKey string, h QueueHandler) error {
	if rs, ok := q.(RouteSubscriber); ok {
		return rs.SubscribeRoute(name, routingKey, h)
	}
	return q.Subscribe(name, h)
}
