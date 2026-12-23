package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// PublishOption tunes Publish.
type PublishOption func(*publishOptions)

type publishOptions struct {
	key string
	// only sends to this endpoint, subscribed or not (SendTest).
	only string
}

// Key makes Publish idempotent per tenant: a second Publish with the same
// key returns the first message and sends nothing new.
func Key(k string) PublishOption { return func(o *publishOptions) { o.key = k } }

const maxKeyLen = 200

// Publish records an event for tenantID and queues one delivery per active
// endpoint subscribed to eventType. Called inside the app's transaction
// (same database, or any domain.Transactor), the message is committed or
// rolled back with the business change (outbox). payload is marshaled to
// JSON; json.RawMessage and []byte are taken as JSON.
func (w *Webhooks) Publish(ctx context.Context, tenantID, eventType string, payload any, opts ...PublishOption) (*Message, error) {
	var o publishOptions
	for _, fn := range opts {
		fn(&o)
	}
	if !w.catalog.Has(eventType) {
		return nil, &Error{Status: ErrUnknownEventType.Status, Code: ErrUnknownEventType.Code, Message: "unknown event type " + eventType}
	}
	if len(o.key) > maxKeyLen || !utf8.ValidString(o.key) || strings.ContainsAny(o.key, "\x00\r\n") {
		return nil, invalidInput("idempotency key: up to 200 characters")
	}
	body, err := marshalPayload(payload)
	if err != nil {
		return nil, err
	}
	if len(body) > w.cfg.MaxPayload {
		return nil, ErrPayloadTooLarge
	}
	now := w.now().UTC()
	m := &Message{ID: "msg_" + strings.ReplaceAll(newID(), "-", ""), TenantID: tenantID, EventType: eventType,
		Payload: body, IdempotencyKey: o.key, CreatedAt: now}
	var out *Message
	err = w.store.InTx(ctx, func(ctx context.Context) error {
		if o.key != "" {
			prev, err := w.store.MessageByKey(ctx, tenantID, o.key)
			if err == nil {
				out = prev
				return nil
			}
			if !errors.Is(err, ErrRecordNotFound) {
				return err
			}
		}
		eps, err := w.store.Endpoints(ctx, tenantID)
		if err != nil {
			return err
		}
		var ds []*Delivery
		for _, e := range eps {
			if e.Status == EndpointActive && (o.only == e.ID || o.only == "" && e.Subscribed(eventType)) {
				ds = append(ds, &Delivery{ID: newID(), MessageID: m.ID, EndpointID: e.ID, TenantID: tenantID,
					Status: DeliveryPending, NextAt: now, CreatedAt: now, UpdatedAt: now})
			}
		}
		if err := w.store.CreateMessage(ctx, m, ds); err != nil {
			return err
		}
		out = m
		domain.AfterCommit(ctx, func(context.Context) {
			domain.DefaultMeter().Counter("webhooks.published").Add(1, "event_type", eventType)
			if len(ds) > 0 {
				w.notify()
			}
		})
		return nil
	})
	if errors.Is(err, ErrDuplicateKey) && !domain.InTx(ctx) {
		// Lost a race with a concurrent Publish of the same key.
		return w.store.MessageByKey(ctx, tenantID, o.key)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func marshalPayload(p any) (json.RawMessage, error) {
	var b []byte
	switch v := p.(type) {
	case json.RawMessage:
		b = v
	case []byte:
		b = v
	default:
		var err error
		if b, err = json.Marshal(p); err != nil {
			return nil, invalidInput("payload: " + err.Error())
		}
	}
	if !json.Valid(b) {
		return nil, invalidInput("payload: not valid JSON")
	}
	return append(json.RawMessage(nil), b...), nil
}

// envelope is the body sent: {"type", "timestamp", "data"} (Standard Webhooks).
func envelope(m *Message) []byte {
	b, _ := json.Marshal(struct {
		Type      string          `json:"type"`
		Timestamp string          `json:"timestamp"`
		Data      json.RawMessage `json:"data"`
	}{m.EventType, m.CreatedAt.UTC().Format(time.RFC3339Nano), m.Payload})
	return b
}
