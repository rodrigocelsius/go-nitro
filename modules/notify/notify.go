package notify

import (
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/mail"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/safehttp"
)

// Notify sends notifications. Build it with New; Start runs the dispatcher.
type Notify struct {
	cfg      Config
	types    Types
	store    Store
	channels map[ChannelName]Channel
	resolver Resolver
	mailFrom MailFrom
	hooks    Hooks
	now      func() time.Time
	log      *slog.Logger
	hub      *hub
	relay    Relay
	unsub    atomic.Pointer[string]
	closing  chan struct{}
	sealer   *sealer
	closeMu  sync.Once
	owner    string
	jitter   func() float64 // in [-1, 1)

	wake    chan struct{}
	runMu   sync.Mutex
	running bool
}

// Option configures New.
type Option func(*Notify)

// WithTypes sets the catalog (required).
func WithTypes(t Types) Option { return func(n *Notify) { n.types = t } }

// WithStore sets the store (default: a MemoryStore).
func WithStore(s Store) Option { return func(n *Notify) { n.store = s } }

// WithMail delivers the Mail channel with s (mail.SMTP, mail.LogSender…).
func WithMail(s mail.Sender) Option {
	return func(n *Notify) { n.channels[Mail] = &mailChannel{sender: s, n: n} }
}

// MailFrom picks a message's sender, such as its tenant's own address
// (m.Notification.TenantID) with the DKIM key of that domain: "" keeps the
// sender's From, a nil DKIM leaves the message unsigned. An error is
// retried like a failed delivery.
type MailFrom func(ctx context.Context, m *Message) (from string, dkim *mail.DKIM, err error)

// WithMailFrom sets the sender of each e-mail (see MailFrom).
func WithMailFrom(f MailFrom) Option { return func(n *Notify) { n.mailFrom = f } }

// WithChannel adds or replaces a channel (SMS, push, or the app's own).
func WithChannel(c Channel) Option { return func(n *Notify) { n.channels[c.Name()] = c } }

// WithResolver finds recipients' contact data from their ids.
func WithResolver(r Resolver) Option { return func(n *Notify) { n.resolver = r } }

// WithHooks sets lifecycle hooks.
func WithHooks(h Hooks) Option { return func(n *Notify) { n.hooks = h } }

// WithClock replaces time.Now (tests).
func WithClock(now func() time.Time) Option { return func(n *Notify) { n.now = now } }

// WithLogger sets the logger (default slog.Default()).
func WithLogger(l *slog.Logger) Option { return func(n *Notify) { n.log = l } }

// New validates the configuration and the catalog: every channel a type
// uses must be available (Mail needs WithMail, Webhook needs
// Hooks.OnWebhook, SMS/Push/WhatsApp need WithChannel).
func New(cfg Config, opts ...Option) (*Notify, error) {
	if err := cfg.defaults(); err != nil {
		return nil, err
	}
	n := &Notify{cfg: cfg, channels: map[ChannelName]Channel{}, now: time.Now, wake: make(chan struct{}, 1), closing: make(chan struct{})}
	n.channels[Log] = logChannel{n: n}
	for _, o := range opts {
		o(n)
	}
	if n.types.m == nil {
		return nil, errors.New("notify: no types (WithTypes(notify.Define(...)))")
	}
	if err := n.types.Err(); err != nil {
		return nil, err
	}
	if n.store == nil {
		n.store = NewMemoryStore()
	}
	if n.log == nil {
		n.log = slog.Default()
	}
	sl, err := newSealer(cfg.Secret)
	if err != nil {
		return nil, err
	}
	n.sealer = sl
	if _, ok := n.channels[Chat]; !ok {
		n.channels[Chat] = &chatChannel{n: n, client: safehttp.Client(n.safeOptions())}
	}
	if n.hooks.OnWebhook != nil {
		n.channels[Webhook] = webhookChannel{fn: n.hooks.OnWebhook}
	}
	for _, t := range n.types.list {
		for _, ch := range t.Channels {
			if ch == InApp {
				continue
			}
			if _, ok := n.channels[ch]; !ok {
				return nil, fmt.Errorf("notify: %s uses channel %s, which is not configured", t.Name, ch)
			}
		}
	}
	n.owner = dispatcherID()
	n.hub = newHub()
	n.hub.relay, n.hub.origin, n.hub.log = n.relay, n.owner, n.log.Warn
	if n.jitter == nil {
		n.jitter = func() float64 { return rand.Float64()*2 - 1 } // #nosec G404 -- retry jitter, not a secret
	}
	return n, nil
}

func dispatcherID() string {
	host, _ := os.Hostname()
	b := make([]byte, 6)
	_, _ = crand.Read(b)
	if len(host) > 40 {
		host = host[:40]
	}
	return host + "-" + hex.EncodeToString(b)
}

func newID() string {
	b := make([]byte, 16)
	_, _ = crand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// Types returns the catalog.
func (n *Notify) Types() Types { return n.types }

// Store returns the store.
func (n *Notify) Store() Store { return n.store }

func (n *Notify) notify() {
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// emit calls Hooks.OnEvent after the transaction in ctx commits.
func (n *Notify) emit(ctx context.Context, e Event) {
	if n.hooks.OnEvent == nil {
		return
	}
	if e.At.IsZero() {
		e.At = n.now().UTC()
	}
	fn := n.hooks.OnEvent
	domain.AfterCommit(ctx, func(ctx context.Context) {
		defer func() {
			if p := recover(); p != nil {
				n.log.Error("notify: OnEvent panicked", "event", string(e.Kind), "panic", p)
			}
		}()
		fn(ctx, e)
	})
}

// digestKey groups a recipient's deliveries of one type (a hash: ids may
// hold any character, the column is plain text).
func digestKey(typ, tenantID, recipientID string) string {
	h := sha256.Sum256([]byte(typ + "\x00" + tenantID + "\x00" + recipientID))
	return hex.EncodeToString(h[:16])
}

// To names recipients by id; the Resolver fills their contact data.
func To(ids ...string) []Recipient {
	out := make([]Recipient, len(ids))
	for i, id := range ids {
		out[i] = Recipient{ID: id}
	}
	return out
}

// SendOption tunes Send.
type SendOption func(*sendOptions)

type sendOptions struct {
	key    string
	at     time.Time
	tenant *string
	locale string
	via    []ChannelName
}

// Key makes Send idempotent per tenant × recipient × type: a second Send
// with the same key returns the first notification and sends nothing.
func Key(k string) SendOption { return func(o *sendOptions) { o.key = k } }

// SendAt delays delivery until t.
func SendAt(t time.Time) SendOption { return func(o *sendOptions) { o.at = t } }

// Tenant sets the tenant of every recipient (default: Recipient.TenantID).
func Tenant(id string) SendOption { return func(o *sendOptions) { o.tenant = &id } }

// Locale renders in locale instead of the recipient's.
func Locale(l string) SendOption { return func(o *sendOptions) { o.locale = l } }

// Via limits delivery to these of the type's channels.
func Via(cs ...ChannelName) SendOption { return func(o *sendOptions) { o.via = append(o.via, cs...) } }

const (
	maxData    = 64 << 10
	maxKeyLen  = 200
	maxIDLen   = 200
	maxBatch   = 1000
	maxLocales = 35
)

func validText(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

// Send records a notification of type typ for each recipient and queues one
// delivery per channel of the type (or of Via). Called inside the app's
// transaction, it commits or rolls back with the business change (outbox).
// In-app items due now are written in the same transaction and pushed to
// open feed streams after the commit. data is marshaled to JSON.
func (n *Notify) Send(ctx context.Context, typ string, to []Recipient, data any, opts ...SendOption) ([]*Notification, error) {
	var o sendOptions
	for _, fn := range opts {
		fn(&o)
	}
	t, ok := n.types.Get(typ)
	if !ok {
		return nil, &Error{Status: ErrUnknownType.Status, Code: ErrUnknownType.Code, Message: "unknown notification type " + typ}
	}
	if len(to) == 0 {
		return nil, ErrNoRecipient
	}
	if len(to) > maxBatch {
		return nil, invalidInput("recipients: up to 1000 per Send")
	}
	if !validText(o.key, maxKeyLen) {
		return nil, invalidInput("key: up to 200 characters, one line")
	}
	if o.locale != "" && (!localeRE.MatchString(o.locale) || len(o.locale) > maxLocales) {
		return nil, invalidInput("locale: a BCP 47 tag such as pt-BR")
	}
	channels := t.Channels
	if len(o.via) > 0 {
		channels = nil
		for _, c := range t.Channels {
			if containsChannel(o.via, c) {
				channels = append(channels, c)
			}
		}
		if len(channels) == 0 {
			return nil, invalidInput("via: none of the type's channels")
		}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, invalidInput("data: " + err.Error())
	}
	if len(raw) > maxData {
		return nil, invalidInput("data: larger than 64 KiB")
	}
	if _, err := t.decode(raw); err != nil {
		return nil, invalidInput("data: does not match the type's sample: " + err.Error())
	}
	for i := range to {
		r := &to[i]
		if o.tenant != nil {
			r.TenantID = *o.tenant
		}
		if r.ID == "" && r.Email == "" && r.Phone == "" {
			return nil, ErrNoRecipient
		}
		if !validText(r.ID, maxIDLen) || !validText(r.TenantID, maxIDLen) || !validText(r.Name, 200) ||
			(r.Email != "" && !mail.ValidAddress(r.Email)) || !validText(r.Phone, 32) ||
			(r.Locale != "" && !localeRE.MatchString(r.Locale)) {
			return nil, invalidInput("recipient: invalid id, e-mail, phone, name or locale")
		}
	}
	now := n.now().UTC()
	at := now
	if !o.at.IsZero() && o.at.After(now) {
		at = o.at.UTC()
	}
	var out []*Notification
	var pushed []*FeedItem
	// Chat posts to the tenant's targets: once per Send and tenant.
	chatDone := map[string]bool{}
	err = n.store.InTx(ctx, func(ctx context.Context) error {
		for _, r := range to {
			if o.key != "" && r.ID != "" {
				prev, err := n.store.NotificationByKey(ctx, r.TenantID, r.ID, typ, o.key)
				if err == nil {
					_ = n.openData(prev)
					out = append(out, prev)
					continue
				}
				if !errors.Is(err, ErrRecordNotFound) {
					return err
				}
			}
			nt := &Notification{ID: "ntf_" + strings.ReplaceAll(newID(), "-", ""), TenantID: r.TenantID, Type: typ, RecipientID: r.ID,
				Recipient: r, Data: raw, Locale: o.locale, IdempotencyKey: o.key, SendAt: at, CreatedAt: now}
			if r.ID == "" {
				nt.IdempotencyKey = ""
			}
			var ds []*Delivery
			var items []*FeedItem
			for _, ch := range channels {
				if ch == InApp && r.ID == "" {
					continue // contacts without an account have no feed
				}
				if ch == Chat {
					if chatDone[r.TenantID] {
						continue
					}
					chatDone[r.TenantID] = true
				}
				d := &Delivery{ID: newID(), NotificationID: nt.ID, TenantID: r.TenantID, RecipientID: r.ID, Type: typ,
					Channel: ch, Status: DeliveryPending, NextAt: at, CreatedAt: now, UpdatedAt: now}
				if t.Digest > 0 && ch.External() && r.ID != "" {
					d.DigestKey = digestKey(typ, r.TenantID, r.ID)
					due, ok, err := n.store.DigestDue(ctx, d.DigestKey, ch)
					if err != nil {
						return err
					}
					if ok {
						d.NextAt = due
					} else {
						d.NextAt = at.Add(t.Digest)
					}
				}
				if ch == InApp && !d.NextAt.After(now) {
					// Delivered at once, in the same transaction.
					item, skip, err := n.inAppItem(ctx, t, nt, now)
					if err != nil {
						return err
					}
					if skip != "" {
						d.Status, d.Error = DeliverySkipped, skip
						n.emit(ctx, n.event(EventSkipped, d, t.Category, skip))
					} else {
						d.Status, d.SentAt = DeliverySent, &now
						items = append(items, item)
						n.emit(ctx, n.event(EventSent, d, t.Category, ""))
					}
				}
				ds = append(ds, d)
			}
			stored := nt
			if t.Sensitive {
				c := *nt
				c.Data = n.sealer.sealData(raw, nt.ID)
				stored = &c
			}
			if err := n.store.CreateNotification(ctx, stored, ds); err != nil {
				return err
			}
			for _, it := range items {
				if err := n.store.AddFeedItem(ctx, it); err != nil {
					return err
				}
				pushed = append(pushed, it)
			}
			out = append(out, nt)
		}
		domain.AfterCommit(ctx, func(context.Context) {
			domain.DefaultMeter().Counter("notify.sent").Add(int64(len(out)), "type", typ)
			for _, it := range pushed {
				n.hub.item(it)
			}
			n.notify()
		})
		return nil
	})
	if errors.Is(err, ErrDuplicateKey) && !domain.InTx(ctx) {
		// Lost a race with a concurrent Send of the same key: try once more,
		// now finding the winner's notification.
		return n.Send(ctx, typ, to, data, opts...)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}
