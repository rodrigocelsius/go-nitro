package webhooks

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// MessageFilter selects a tenant's messages.
type MessageFilter struct {
	EventType string // "" = any
	// EndpointID keeps the messages sent to one endpoint ("" = any).
	EndpointID string
	Since      time.Time // zero = any
	// Cursor continues a listing (MessagePage.Next); "" starts at the newest.
	Cursor string
	// Limit per page: 1–100, default 50.
	Limit int
}

// MessagePage is one page of messages, newest first.
type MessagePage struct {
	Messages []*Message `json:"messages"`
	// Next is the cursor of the following page; "" on the last one.
	Next string `json:"next,omitempty"`
}

// MessageDetail is a message with its deliveries.
type MessageDetail struct {
	*Message
	Deliveries []*Delivery `json:"deliveries"`
}

const (
	defaultPage = 50
	maxPage     = 100
)

func encodeCursor(m *Message) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(m.CreatedAt.UnixNano(), 10) + "|" + m.ID))
}

func decodeCursor(c string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil || len(raw) > 200 {
		return time.Time{}, "", invalidInput("cursor: malformed")
	}
	ns, id, ok := strings.Cut(string(raw), "|")
	n, err := strconv.ParseInt(ns, 10, 64)
	if !ok || err != nil || !strings.HasPrefix(id, "msg_") {
		return time.Time{}, "", invalidInput("cursor: malformed")
	}
	return time.Unix(0, n).UTC(), id, nil
}

// Messages lists tenantID's messages, newest first, a page at a time.
func (w *Webhooks) Messages(ctx context.Context, tenantID string, f MessageFilter) (*MessagePage, error) {
	if f.EventType != "" && !w.catalog.Has(f.EventType) {
		return nil, &Error{Status: ErrUnknownEventType.Status, Code: ErrUnknownEventType.Code, Message: "unknown event type " + f.EventType}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultPage
	}
	limit = min(limit, maxPage)
	if f.EndpointID != "" {
		if _, err := w.Endpoint(ctx, tenantID, f.EndpointID); err != nil {
			return nil, err
		}
	}
	q := MessageQuery{TenantID: tenantID, EventType: f.EventType, EndpointID: f.EndpointID, Since: f.Since, Limit: limit + 1}
	if f.Cursor != "" {
		at, id, err := decodeCursor(f.Cursor)
		if err != nil {
			return nil, err
		}
		q.AfterAt, q.AfterID = at, id
	}
	list, err := w.store.Messages(ctx, q)
	if err != nil {
		return nil, err
	}
	page := &MessagePage{Messages: list}
	if len(list) > limit {
		page.Messages = list[:limit]
		page.Next = encodeCursor(list[limit-1])
	}
	if page.Messages == nil {
		page.Messages = []*Message{}
	}
	return page, nil
}

// Message returns one of tenantID's messages with its deliveries
// (ErrNotFound for another tenant's).
func (w *Webhooks) Message(ctx context.Context, tenantID, id string) (*MessageDetail, error) {
	m, err := w.message(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	ds, err := w.store.Deliveries(ctx, id)
	if err != nil {
		return nil, err
	}
	if ds == nil {
		ds = []*Delivery{}
	}
	return &MessageDetail{Message: m, Deliveries: ds}, nil
}

func (w *Webhooks) message(ctx context.Context, tenantID, id string) (*Message, error) {
	m, err := w.store.MessageByID(ctx, id)
	if errors.Is(err, ErrRecordNotFound) || (err == nil && m.TenantID != tenantID) {
		return nil, ErrNotFound
	}
	return m, err
}

// Attempts lists the HTTP calls made for one of tenantID's messages.
func (w *Webhooks) Attempts(ctx context.Context, tenantID, messageID string) ([]*Attempt, error) {
	if _, err := w.message(ctx, tenantID, messageID); err != nil {
		return nil, err
	}
	list, err := w.store.Attempts(ctx, messageID)
	if list == nil && err == nil {
		list = []*Attempt{}
	}
	return list, err
}

// Resend sends a message again, delivered or not, to every endpoint that
// had it or only to endpointID; it returns how many deliveries were queued.
// Deliveries still pending are left alone.
func (w *Webhooks) Resend(ctx context.Context, tenantID, messageID, endpointID string) (int, error) {
	if _, err := w.message(ctx, tenantID, messageID); err != nil {
		return 0, err
	}
	if endpointID != "" {
		if _, err := w.Endpoint(ctx, tenantID, endpointID); err != nil {
			return 0, err
		}
	}
	return w.requeue(ctx, RequeueQuery{TenantID: tenantID, MessageID: messageID, EndpointID: endpointID})
}

// Recover sends again the messages that failed for an endpoint since a
// date (after an outage on the receiver's side, or before re-enabling it).
func (w *Webhooks) Recover(ctx context.Context, tenantID, endpointID string, since time.Time) (int, error) {
	if since.IsZero() {
		return 0, invalidInput("since: required")
	}
	if _, err := w.Endpoint(ctx, tenantID, endpointID); err != nil {
		return 0, err
	}
	return w.requeue(ctx, RequeueQuery{TenantID: tenantID, EndpointID: endpointID, Since: since.UTC(), FailedOnly: true})
}

func (w *Webhooks) requeue(ctx context.Context, q RequeueQuery) (int, error) {
	n, err := w.store.Requeue(ctx, q, w.now().UTC())
	if err == nil && n > 0 {
		domain.AfterCommit(ctx, func(context.Context) { w.notify() })
	}
	return n, err
}

// SendTest publishes a webhook.test message to one active endpoint only.
func (w *Webhooks) SendTest(ctx context.Context, tenantID, endpointID string) (*Message, error) {
	e, err := w.Endpoint(ctx, tenantID, endpointID)
	if err != nil {
		return nil, err
	}
	if e.Status != EndpointActive {
		return nil, ErrEndpointDisabled
	}
	return w.Publish(ctx, tenantID, TestEvent, map[string]any{"test": true, "endpoint_id": e.ID}, func(o *publishOptions) { o.only = e.ID })
}
