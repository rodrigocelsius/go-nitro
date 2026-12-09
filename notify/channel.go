package notify

import (
	"context"
	"encoding/json"
)

// ChannelName names a delivery channel.
type ChannelName string

// Channels of the core and of the submodules.
const (
	Mail     ChannelName = "mail"
	InApp    ChannelName = "inapp"
	Chat     ChannelName = "chat"
	Log      ChannelName = "log"
	Webhook  ChannelName = "webhook"
	SMS      ChannelName = "sms"
	Push     ChannelName = "push"
	WhatsApp ChannelName = "whatsapp"
)

// External reports whether the channel leaves the app (rate limits apply).
func (c ChannelName) External() bool { return c != InApp && c != Log && c != Webhook }

// Recipient is who a notification is for. With only ID, the Resolver fills
// the rest.
type Recipient struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id,omitempty"`
	Email    string `json:"email,omitempty"`
	Phone    string `json:"phone,omitempty"`
	Name     string `json:"name,omitempty"`
	Locale   string `json:"locale,omitempty"`
}

// Resolver finds a recipient's contact data from its id (identity's
// accounts, the app's users table…). ErrNotFound skips the notification.
type Resolver interface {
	Resolve(ctx context.Context, tenantID, id string) (Recipient, error)
}

// ResolverFunc adapts a function to Resolver.
type ResolverFunc func(ctx context.Context, tenantID, id string) (Recipient, error)

func (f ResolverFunc) Resolve(ctx context.Context, tenantID, id string) (Recipient, error) {
	return f(ctx, tenantID, id)
}

// Message is a rendered notification on its way through one channel.
type Message struct {
	// ID is the delivery id: stable across retries, a good idempotency key
	// for providers.
	ID           string
	Notification *Notification
	Channel      ChannelName
	Recipient    Recipient
	Locale       string
	Category     string
	// Subject, Text and HTML are the e-mail (mail.subject.txt, mail.txt,
	// mail.html); Title, Body and URL the short forms (inapp.txt, chat.txt…).
	Subject string
	Text    string
	HTML    string
	Title   string
	Body    string
	URL     string
	// Items are the data of every notification folded into a digest.
	Items []json.RawMessage
	// Unsubscribe is the one-click link of the recipient for this category
	// ("" for Required types).
	Unsubscribe string
}

// Channel delivers messages. Return Permanent(err) when retrying will not
// help; other errors are retried on the schedule.
type Channel interface {
	Name() ChannelName
	Deliver(ctx context.Context, m *Message) error
}
