package notify

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Notification is one event for one recipient (row of ntf_notifications).
type Notification struct {
	ID          string `json:"id"`
	TenantID    string `json:"-"`
	Type        string `json:"type"`
	RecipientID string `json:"recipient_id"`
	// Recipient is the contact data given to Send; with only an id the
	// Resolver is asked at delivery time. Never shown by the API.
	Recipient Recipient       `json:"-"`
	Data      json.RawMessage `json:"data"`
	// Locale chosen by Send (overrides the recipient's).
	Locale string `json:"locale,omitempty"`
	// IdempotencyKey, unique per tenant × recipient × type.
	IdempotencyKey string    `json:"-"`
	SendAt         time.Time `json:"send_at"`
	CreatedAt      time.Time `json:"created_at"`
}

// DeliveryStatus is pending, sent, failed or skipped.
type DeliveryStatus string

const (
	DeliveryPending DeliveryStatus = "pending"
	DeliverySent    DeliveryStatus = "sent"
	DeliveryFailed  DeliveryStatus = "failed"
	// DeliverySkipped: turned off by a preference, over the rate limit, or
	// folded into a digest (FoldedInto).
	DeliverySkipped DeliveryStatus = "skipped"
)

// Delivery is a notification on its way through one channel (row of
// ntf_deliveries).
type Delivery struct {
	ID             string         `json:"id"`
	NotificationID string         `json:"notification_id"`
	TenantID       string         `json:"-"`
	RecipientID    string         `json:"recipient_id"`
	Type           string         `json:"type"`
	Channel        ChannelName    `json:"channel"`
	Status         DeliveryStatus `json:"status"`
	Attempts       int            `json:"attempts"`
	NextAt         time.Time      `json:"next_at"`
	LeaseOwner     string         `json:"-"`
	LeaseUntil     *time.Time     `json:"-"`
	// DigestKey groups deliveries sent as one digest ("" = none).
	DigestKey string `json:"-"`
	// FoldedInto is the delivery that carried this one in a digest.
	FoldedInto string     `json:"folded_into,omitempty"`
	Error      string     `json:"error,omitempty"`
	SentAt     *time.Time `json:"sent_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// FeedItem is an entry of a recipient's in-app feed (row of ntf_feed).
type FeedItem struct {
	ID             string          `json:"id"`
	TenantID       string          `json:"-"`
	RecipientID    string          `json:"-"`
	NotificationID string          `json:"notification_id"`
	Type           string          `json:"type"`
	Title          string          `json:"title"`
	Body           string          `json:"body"`
	URL            string          `json:"url,omitempty"`
	Data           json.RawMessage `json:"data,omitempty"`
	ReadAt         *time.Time      `json:"read_at,omitempty"`
	ArchivedAt     *time.Time      `json:"-"`
	CreatedAt      time.Time       `json:"created_at"`
}

// Preference turns a category on or off on a channel for a recipient (row
// of ntf_preferences). Missing rows mean on.
type Preference struct {
	TenantID    string      `json:"-"`
	RecipientID string      `json:"-"`
	Category    string      `json:"category"`
	Channel     ChannelName `json:"channel"`
	Enabled     bool        `json:"enabled"`
}

// ChatTarget is a tenant's incoming-webhook URL on a chat service (row of
// ntf_chat_targets).
type ChatTarget struct {
	ID       string `json:"id"`
	TenantID string `json:"-"`
	// Kind is slack, discord, teams or gchat.
	Kind string `json:"kind"`
	// URL is sealed at rest and never returned whole.
	URL         string    `json:"-"`
	Description string    `json:"description"`
	Categories  []string  `json:"categories"`
	CreatedAt   time.Time `json:"created_at"`
}

// Device is a recipient's push destination (row of ntf_devices): an FCM
// registration token or a Web Push subscription.
type Device struct {
	ID          string `json:"id"`
	TenantID    string `json:"-"`
	RecipientID string `json:"-"`
	// Kind names the PushSender that delivers to it (fcm, webpush).
	Kind string `json:"kind"`
	// Token is sealed at rest and never returned by the API.
	Token string `json:"-"`
	// TokenHash (HMAC of the token) finds a device registered twice.
	TokenHash  string    `json:"-"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// FeedQuery selects a recipient's feed items, newest first; archived items
// are left out.
type FeedQuery struct {
	TenantID    string
	RecipientID string
	UnreadOnly  bool
	// AfterAt/AfterID continue a listing (older than this item).
	AfterAt time.Time
	AfterID string
	Limit   int
}

// DeliveryQuery selects a tenant's deliveries, newest first.
type DeliveryQuery struct {
	TenantID    string
	RecipientID string         // "" = any
	Status      DeliveryStatus // "" = any
	Channel     ChannelName    // "" = any
	Type        string         // "" = any
	AfterAt     time.Time
	AfterID     string
	Limit       int
}

// Finish is how a dispatcher closes one try of a delivery.
type Finish struct {
	Status   DeliveryStatus
	Attempts int
	NextAt   time.Time
	Error    string
	SentAt   *time.Time
}

// Store persists notifications, deliveries, the feed, preferences and chat
// targets. MemoryStore is the default; notify/sqlstore implements it on
// Postgres and SQLite; notifytest.StoreSuite checks an implementation.
type Store interface {
	// InTx runs fn in a transaction; a nested call, or a transaction the
	// app opened (domain.BeginTxScope), is joined.
	InTx(ctx context.Context, fn func(ctx context.Context) error) error

	// CreateNotification stores n and its deliveries. ErrDuplicateKey when
	// the key is taken for the same tenant, recipient and type.
	CreateNotification(ctx context.Context, n *Notification, deliveries []*Delivery) error
	NotificationByID(ctx context.Context, id string) (*Notification, error)
	NotificationByKey(ctx context.Context, tenantID, recipientID, typ, key string) (*Notification, error)
	// Deliveries lists a notification's deliveries.
	Deliveries(ctx context.Context, notificationID string) ([]*Delivery, error)
	DeliveryByID(ctx context.Context, id string) (*Delivery, error)
	ListDeliveries(ctx context.Context, q DeliveryQuery) ([]*Delivery, error)

	// ClaimDeliveries leases up to limit pending deliveries due at now
	// whose lease is free or expired; each is claimed by one caller only.
	ClaimDeliveries(ctx context.Context, owner string, now, leaseUntil time.Time, limit int) ([]*Delivery, error)
	// FinishDelivery applies f while owner holds the lease (ErrLeaseLost
	// otherwise) and frees it.
	FinishDelivery(ctx context.Context, id, owner string, f Finish) error
	// FoldDigest marks the other pending, unleased deliveries with into's
	// DigestKey and channel as skipped, folded into into.ID, and returns
	// every delivery folded into it so far, oldest first.
	FoldDigest(ctx context.Context, into *Delivery, now time.Time) ([]*Delivery, error)
	// DigestDue returns when an unleased pending delivery with digestKey on
	// channel is due (ok false when there is none): new ones join it.
	DigestDue(ctx context.Context, digestKey string, channel ChannelName) (time.Time, bool, error)
	// Requeue makes a sent, failed or skipped delivery pending at now with
	// a fresh schedule.
	Requeue(ctx context.Context, id string, now time.Time) error
	// TakeSendSlot takes one of a recipient's limit send slots on channel
	// for deliveryID, held until until; false when every slot is held past
	// now. Taking is atomic across replicas (the rate limit never lets more
	// than limit through per window). Not part of the ambient transaction.
	TakeSendSlot(ctx context.Context, tenantID, recipientID string, channel ChannelName, deliveryID string, limit int,
		now, until time.Time) (bool, error)
	// ReleaseSendSlot frees the slot deliveryID holds (it was not sent).
	ReleaseSendSlot(ctx context.Context, deliveryID string, now time.Time) error
	// Pending counts pending deliveries (a gauge).
	Pending(ctx context.Context) (int, error)

	AddFeedItem(ctx context.Context, item *FeedItem) error
	FeedItems(ctx context.Context, q FeedQuery) ([]*FeedItem, error)
	UnreadCount(ctx context.Context, tenantID, recipientID string) (int, error)
	// MarkRead marks one unread item read; ErrRecordNotFound when it is not
	// the recipient's (or archived).
	MarkRead(ctx context.Context, tenantID, recipientID, id string, now time.Time) error
	MarkAllRead(ctx context.Context, tenantID, recipientID string, now time.Time) (int, error)
	ArchiveFeedItem(ctx context.Context, tenantID, recipientID, id string, now time.Time) error

	// Preferences lists the rows a recipient saved.
	Preferences(ctx context.Context, tenantID, recipientID string) ([]Preference, error)
	// SetPreferences upserts rows (by category and channel).
	SetPreferences(ctx context.Context, tenantID, recipientID string, prefs []Preference) error

	CreateChatTarget(ctx context.Context, t *ChatTarget) error
	ChatTargets(ctx context.Context, tenantID string) ([]*ChatTarget, error)
	DeleteChatTarget(ctx context.Context, tenantID, id string) error

	// SaveDevice inserts d, or when the recipient already has the same
	// kind and TokenHash, updates that row's Token and LastSeenAt; it
	// returns the stored device.
	SaveDevice(ctx context.Context, d *Device) (*Device, error)
	// Devices lists a recipient's devices, most recently seen first.
	Devices(ctx context.Context, tenantID, recipientID string) ([]*Device, error)
	// DeleteDevice removes one of the recipient's devices.
	DeleteDevice(ctx context.Context, tenantID, recipientID, id string) error

	// Purge deletes notifications (with deliveries) created before before,
	// except those with a pending delivery, and feed items created before
	// before. It returns how many rows of both it deleted.
	Purge(ctx context.Context, before time.Time) (int, error)
}

// Store errors.
var (
	ErrRecordNotFound = errors.New("notify: record not found")
	ErrDuplicateKey   = errors.New("notify: duplicate idempotency key")
	ErrLeaseLost      = errors.New("notify: delivery lease lost")
)
