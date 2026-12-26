package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// EndpointStatus is active or disabled.
type EndpointStatus string

const (
	EndpointActive   EndpointStatus = "active"
	EndpointDisabled EndpointStatus = "disabled"
)

// Endpoint is a URL of a tenant that receives messages (row of wh_endpoints).
type Endpoint struct {
	ID          string `json:"id"`
	TenantID    string `json:"-"`
	URL         string `json:"url"`
	Description string `json:"description"`
	// EventTypes filters the messages it receives; empty means all.
	EventTypes []string `json:"event_types"`
	// Format is the shape of its deliveries (WithFormat); empty: Standard Webhooks.
	Format string `json:"format,omitempty"`
	// Secret and PrevSecret are sealed (AES-256-GCM); PrevSecret signs too
	// until PrevUntil, after a rotation.
	Secret     string         `json:"-"`
	PrevSecret string         `json:"-"`
	PrevUntil  *time.Time     `json:"-"`
	Status     EndpointStatus `json:"status"`
	// DisabledReason says why it was disabled ("gone", "failing", "manual").
	DisabledReason string `json:"disabled_reason,omitempty"`
	// FailingSince is the first failure after the last success.
	FailingSince *time.Time `json:"failing_since,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// Subscribed reports whether the endpoint receives eventType.
func (e *Endpoint) Subscribed(eventType string) bool {
	return len(e.EventTypes) == 0 || slices.Contains(e.EventTypes, eventType)
}

func (e *Endpoint) clone() *Endpoint {
	c := *e
	c.EventTypes = slices.Clone(e.EventTypes)
	c.PrevUntil, c.FailingSince = timePtr(e.PrevUntil), timePtr(e.FailingSince)
	return &c
}

// Message is one published event (row of wh_messages). Its ID is the
// webhook-id header, stable across attempts.
type Message struct {
	ID        string          `json:"id"`
	TenantID  string          `json:"-"`
	EventType string          `json:"event_type"`
	Payload   json.RawMessage `json:"payload"`
	// IdempotencyKey, unique per tenant, makes a repeated Publish return the
	// first message.
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

func (m *Message) clone() *Message {
	c := *m
	c.Payload = slices.Clone(m.Payload)
	return &c
}

// DeliveryStatus is pending, succeeded or failed.
type DeliveryStatus string

const (
	DeliveryPending   DeliveryStatus = "pending"
	DeliverySucceeded DeliveryStatus = "succeeded"
	DeliveryFailed    DeliveryStatus = "failed"
)

// Delivery is a message on its way to one endpoint (row of wh_deliveries).
type Delivery struct {
	ID         string         `json:"id"`
	MessageID  string         `json:"message_id"`
	EndpointID string         `json:"endpoint_id"`
	TenantID   string         `json:"-"`
	Status     DeliveryStatus `json:"status"`
	// Attempts made since the delivery was (re)queued.
	Attempts int `json:"attempts"`
	// NextAt is when the next attempt is due (pending only).
	NextAt     time.Time  `json:"next_at"`
	LeaseOwner string     `json:"-"`
	LeaseUntil *time.Time `json:"-"`
	// LastStatus is the HTTP status of the last attempt (0: no response).
	LastStatus int       `json:"last_status"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (d *Delivery) clone() *Delivery {
	c := *d
	c.LeaseUntil = timePtr(d.LeaseUntil)
	return &c
}

// Attempt is one HTTP call of a delivery (row of wh_attempts).
type Attempt struct {
	ID         string    `json:"id"`
	DeliveryID string    `json:"delivery_id"`
	MessageID  string    `json:"message_id"`
	EndpointID string    `json:"endpoint_id"`
	At         time.Time `json:"at"`
	// StatusCode is 0 when no response arrived (timeout, network, refused address).
	StatusCode int   `json:"status_code"`
	LatencyMS  int64 `json:"latency_ms"`
	// Response is the start of the receiver's body (MaxResponse bytes).
	Response string `json:"response,omitempty"`
	Error    string `json:"error,omitempty"`
}

// MessageQuery selects a tenant's messages, newest first.
type MessageQuery struct {
	TenantID  string
	EventType string // "" = any
	// EndpointID keeps the messages sent to one endpoint ("" = any).
	EndpointID string
	Since      time.Time // zero = any
	// After continues a listing: messages older than this (CreatedAt, ID).
	AfterAt time.Time
	AfterID string
	Limit   int
}

// RequeueQuery selects deliveries of a tenant to send again.
type RequeueQuery struct {
	TenantID   string
	MessageID  string    // "" = any
	EndpointID string    // "" = any
	Since      time.Time // messages created at or after (zero = any)
	// FailedOnly skips succeeded deliveries (recovery); otherwise both
	// succeeded and failed ones are sent again (resend). Pending ones are
	// left alone.
	FailedOnly bool
}

// Finish is how a dispatcher closes one try of a delivery.
type Finish struct {
	Status     DeliveryStatus
	Attempts   int
	NextAt     time.Time
	LastStatus int
	// Attempt is recorded with it; nil when the delivery was only postponed
	// (open circuit) or closed without a call (disabled endpoint).
	Attempt *Attempt
}

// Store persists endpoints, messages, deliveries and attempts. MemoryStore
// is the default; webhooks/sqlstore implements it on Postgres and SQLite.
// webhookstest.StoreSuite checks an implementation.
type Store interface {
	// InTx runs fn in a transaction; a nested call joins the outer one, and a
	// transaction the app opened (domain.BeginTxScope) is joined too.
	InTx(ctx context.Context, fn func(ctx context.Context) error) error

	CreateEndpoint(ctx context.Context, e *Endpoint) error
	// EndpointByID returns ErrRecordNotFound when missing.
	EndpointByID(ctx context.Context, id string) (*Endpoint, error)
	// Endpoints lists a tenant's endpoints, oldest first.
	Endpoints(ctx context.Context, tenantID string) ([]*Endpoint, error)
	// UpdateEndpoint replaces the row with e.ID (ErrRecordNotFound when missing).
	UpdateEndpoint(ctx context.Context, e *Endpoint) error
	// DeleteEndpoint removes it with its deliveries and attempts.
	DeleteEndpoint(ctx context.Context, id string) error
	// SetEndpointFailing records the first failure after a success: since
	// is written only while failing_since is empty; nil clears it.
	SetEndpointFailing(ctx context.Context, id string, since *time.Time) error
	// DisableEndpoint disables an active endpoint and reports whether this
	// call did it (one caller wins across replicas).
	DisableEndpoint(ctx context.Context, id, reason string, now time.Time) (bool, error)

	// CreateMessage stores m and its deliveries. ErrDuplicateKey when the
	// tenant already has a message with m.IdempotencyKey.
	CreateMessage(ctx context.Context, m *Message, deliveries []*Delivery) error
	MessageByID(ctx context.Context, id string) (*Message, error)
	MessageByKey(ctx context.Context, tenantID, key string) (*Message, error)
	Messages(ctx context.Context, q MessageQuery) ([]*Message, error)
	// Deliveries lists a message's deliveries.
	Deliveries(ctx context.Context, messageID string) ([]*Delivery, error)
	// Attempts lists a message's attempts, oldest first.
	Attempts(ctx context.Context, messageID string) ([]*Attempt, error)

	// ClaimDeliveries leases up to limit pending deliveries due at now whose
	// lease is free or expired, to owner until leaseUntil. A delivery is
	// claimed by one caller only, across replicas.
	ClaimDeliveries(ctx context.Context, owner string, now, leaseUntil time.Time, limit int) ([]*Delivery, error)
	// FinishDelivery applies f to delivery id and frees the lease, only while
	// owner holds it (ErrLeaseLost otherwise), and records f.Attempt.
	FinishDelivery(ctx context.Context, id, owner string, f Finish) error
	// Requeue makes the selected deliveries pending at now with a fresh
	// schedule and returns how many.
	Requeue(ctx context.Context, q RequeueQuery, now time.Time) (int, error)
	// Pending counts pending deliveries (a gauge).
	Pending(ctx context.Context) (int, error)

	// Purge deletes messages created before before, with their deliveries
	// and attempts, and expired remembered ids.
	Purge(ctx context.Context, before, now time.Time) (int, error)

	// Remember records key until expires and reports whether it was new
	// (false: seen and not expired). Inbound replay protection.
	Remember(ctx context.Context, key string, expires, now time.Time) (bool, error)
}

// Store errors.
var (
	ErrRecordNotFound = errors.New("webhooks: record not found")
	ErrDuplicateKey   = errors.New("webhooks: duplicate idempotency key")
	ErrLeaseLost      = errors.New("webhooks: delivery lease lost")
)

func timePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := *t
	return &c
}
