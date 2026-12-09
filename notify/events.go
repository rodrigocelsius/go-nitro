package notify

import (
	"context"
	"time"
)

// EventKind names an event of the notification lifecycle.
type EventKind string

// Events sent to Hooks.OnEvent.
const (
	EventSent         EventKind = "delivery.sent"
	EventFailed       EventKind = "delivery.failed"  // retries exhausted or permanent error
	EventSkipped      EventKind = "delivery.skipped" // preference, rate limit or digest
	EventUnsubscribed EventKind = "recipient.unsubscribed"
)

// Event describes something that happened, after it was committed. It never
// carries contact data or message bodies.
type Event struct {
	Kind           EventKind
	TenantID       string
	RecipientID    string
	NotificationID string
	DeliveryID     string
	Type           string
	Channel        ChannelName
	Category       string
	// Reason details failures and skips.
	Reason string
	At     time.Time
}

// Hooks let the app take part in delivery.
type Hooks struct {
	// OnEvent receives every Event (audit, metrics). It must not block.
	OnEvent func(ctx context.Context, e Event)
	// OnWebhook delivers the Webhook channel: link it to webhooks.Publish.
	// An error is retried like any channel's.
	OnWebhook func(ctx context.Context, m *Message) error
}
