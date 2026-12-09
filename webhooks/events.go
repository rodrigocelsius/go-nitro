package webhooks

import (
	"context"
	"time"
)

// EventKind names something that happened to endpoints or messages.
type EventKind string

const (
	EventEndpointCreated  EventKind = "endpoint.created"
	EventEndpointUpdated  EventKind = "endpoint.updated"
	EventEndpointDeleted  EventKind = "endpoint.deleted"
	EventEndpointDisabled EventKind = "endpoint.disabled" // Reason: gone, failing, manual
	EventEndpointEnabled  EventKind = "endpoint.enabled"
	EventSecretRotated    EventKind = "secret.rotated"
	EventMessageFailed    EventKind = "message.failed" // a delivery used every attempt
)

// Notice is delivered to Hooks.OnEvent after the change is committed.
type Notice struct {
	Kind       EventKind `json:"kind"`
	TenantID   string    `json:"tenant_id"`
	EndpointID string    `json:"endpoint_id,omitempty"`
	MessageID  string    `json:"message_id,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	At         time.Time `json:"at"`
}

// Hooks lets the app react, e.g. telling a tenant (through notify) that its
// endpoint was disabled.
type Hooks struct {
	OnEvent func(ctx context.Context, n Notice)
}
