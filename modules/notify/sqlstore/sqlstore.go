// Package sqlstore is the production notify.Store: BLinq over Postgres or
// SQLite (data/adapter/sql), joining the database's ambient transactions,
// with goose migrations embedded.
//
//	db, _ := sqladapter.OpenEnv(ctx)
//	_ = sqlstore.Migrate(ctx, db)
//	n, _ := notify.New(cfg, notify.WithStore(sqlstore.New(db)), …)
//
// Send inside the app's db.InTx writes the notification with the business
// change (outbox). Deliveries are leased with conditional UPDATEs, so any
// number of replicas can dispatch.
package sqlstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/blinq/v3/expr"
	"github.com/rodrigocelsius/go-nitro/blinq/v3/field"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
	pgxadapter "github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v3"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

// DefaultPrefix of the notify tables.
const DefaultPrefix = "ntf_"

type options struct{ prefix string }

// Option customizes New and Migrate.
type Option func(*options)

// WithPrefix changes the table prefix (default "ntf_"); use the same in Migrate.
func WithPrefix(p string) Option { return func(o *options) { o.prefix = p } }

// Store implements notify.Store on a SQL database.
type Store struct {
	db            *sqladapter.DB
	notifications *sqladapter.Store[notificationRow]
	deliveries    *sqladapter.Store[deliveryRow]
	feed          *sqladapter.Store[feedRow]
	prefs         *sqladapter.Store[prefRow]
	chats         *sqladapter.Store[chatRow]
	devices       *sqladapter.Store[deviceRow]
	slots         *sqladapter.Store[slotRow]
	n             notificationCols
	d             deliveryCols
	f             feedCols
	p             prefCols
	c             chatCols
	v             deviceCols
	r             slotCols
}

var _ notify.Store = (*Store)(nil)

// New returns a Store on db. Run Migrate (or the app's migrations) first.
func New(db *sqladapter.DB, opts ...Option) *Store {
	o := options{prefix: DefaultPrefix}
	for _, fn := range opts {
		fn(&o)
	}
	p := o.prefix
	return &Store{
		db:            db,
		notifications: sqladapter.StoreOf[notificationRow](db, p+"notifications"),
		deliveries:    sqladapter.StoreOf[deliveryRow](db, p+"deliveries"),
		feed:          sqladapter.StoreOf[feedRow](db, p+"feed"),
		prefs:         sqladapter.StoreOf[prefRow](db, p+"preferences", "recipient_id"),
		chats:         sqladapter.StoreOf[chatRow](db, p+"chat_targets"),
		devices:       sqladapter.StoreOf[deviceRow](db, p+"devices"),
		slots:         sqladapter.StoreOf[slotRow](db, p+"rate_slots"),
		n:             newNotificationCols(p + "notifications"),
		d:             newDeliveryCols(p + "deliveries"),
		f:             newFeedCols(p + "feed"),
		p:             newPrefCols(p + "preferences"),
		c:             newChatCols(p + "chat_targets"),
		v:             newDeviceCols(p + "devices"),
		r:             newSlotCols(p + "rate_slots"),
	}
}

// InTx implements notify.Store with the database's ambient transaction.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.db.InTx(ctx, fn)
}

func notFound(err error) error {
	if errors.Is(err, pgxadapter.ErrNotFound) {
		return notify.ErrRecordNotFound
	}
	return err
}

func uniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "23505") || strings.Contains(m, "unique constraint") || strings.Contains(m, "duplicate key")
}

func validID(id string) bool {
	_, err := nitrouuid.Parse(id)
	return err == nil
}

func uid(s string) nitrouuid.UUID {
	u, _ := nitrouuid.Parse(s)
	return u
}

func utc(t time.Time) time.Time { return t.UTC() }

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// --- notifications ---

type notificationRow struct {
	ID             string    `db:"id"`
	TenantID       string    `db:"tenant_id"`
	Type           string    `db:"type"`
	RecipientID    string    `db:"recipient_id"`
	Recipient      string    `db:"recipient"`
	Data           string    `db:"data"`
	Locale         string    `db:"locale"`
	IdempotencyKey *string   `db:"idempotency_key"`
	SendAt         time.Time `db:"send_at"`
	CreatedAt      time.Time `db:"created_at"`
}

func (r *notificationRow) notification() *notify.Notification {
	n := &notify.Notification{ID: r.ID, TenantID: r.TenantID, Type: r.Type, RecipientID: r.RecipientID,
		Data: json.RawMessage(r.Data), Locale: r.Locale, SendAt: utc(r.SendAt), CreatedAt: utc(r.CreatedAt)}
	_ = json.Unmarshal([]byte(r.Recipient), &n.Recipient)
	if r.IdempotencyKey != nil {
		n.IdempotencyKey = *r.IdempotencyKey
	}
	return n
}

type notificationCols struct {
	ID, TenantID, Type, RecipientID, Key field.Field[string]
	CreatedAt                            field.Field[time.Time]
}

func newNotificationCols(t string) notificationCols {
	s := func(c string) field.Field[string] { return field.Col[string](t, c) }
	return notificationCols{ID: s("id"), TenantID: s("tenant_id"), Type: s("type"), RecipientID: s("recipient_id"),
		Key: s("idempotency_key"), CreatedAt: field.Col[time.Time](t, "created_at")}
}

// --- deliveries ---

type deliveryRow struct {
	ID             nitrouuid.UUID `db:"id"`
	NotificationID string         `db:"notification_id"`
	TenantID       string         `db:"tenant_id"`
	RecipientID    string         `db:"recipient_id"`
	Type           string         `db:"type"`
	Channel        string         `db:"channel"`
	Status         string         `db:"status"`
	Attempts       int            `db:"attempts"`
	NextAt         time.Time      `db:"next_at"`
	LeaseOwner     string         `db:"lease_owner"`
	LeaseUntil     *time.Time     `db:"lease_until"`
	DigestKey      string         `db:"digest_key"`
	FoldedInto     string         `db:"folded_into"`
	Error          string         `db:"error"`
	SentAt         *time.Time     `db:"sent_at"`
	CreatedAt      time.Time      `db:"created_at"`
	UpdatedAt      time.Time      `db:"updated_at"`
}

func rowOfDelivery(d *notify.Delivery) *deliveryRow {
	return &deliveryRow{ID: uid(d.ID), NotificationID: d.NotificationID, TenantID: d.TenantID, RecipientID: d.RecipientID, Type: d.Type,
		Channel: string(d.Channel), Status: string(d.Status), Attempts: d.Attempts, NextAt: utc(d.NextAt), LeaseOwner: d.LeaseOwner,
		LeaseUntil: utcPtr(d.LeaseUntil), DigestKey: d.DigestKey, FoldedInto: d.FoldedInto, Error: d.Error, SentAt: utcPtr(d.SentAt),
		CreatedAt: utc(d.CreatedAt), UpdatedAt: utc(d.UpdatedAt)}
}

func (r *deliveryRow) delivery() *notify.Delivery {
	return &notify.Delivery{ID: r.ID.String(), NotificationID: r.NotificationID, TenantID: r.TenantID, RecipientID: r.RecipientID,
		Type: r.Type, Channel: notify.ChannelName(r.Channel), Status: notify.DeliveryStatus(r.Status), Attempts: r.Attempts,
		NextAt: utc(r.NextAt), LeaseOwner: r.LeaseOwner, LeaseUntil: utcPtr(r.LeaseUntil), DigestKey: r.DigestKey,
		FoldedInto: r.FoldedInto, Error: r.Error, SentAt: utcPtr(r.SentAt), CreatedAt: utc(r.CreatedAt), UpdatedAt: utc(r.UpdatedAt)}
}

func deliveries(rows []deliveryRow) []*notify.Delivery {
	out := make([]*notify.Delivery, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].delivery())
	}
	return out
}

type deliveryCols struct {
	ID, NotificationID, TenantID, RecipientID, Type, Channel, Status, LeaseOwner, DigestKey, FoldedInto, Error field.Field[string]
	Attempts                                                                                                   field.Field[int]
	NextAt, CreatedAt, UpdatedAt                                                                               field.Field[time.Time]
	LeaseUntil, SentAt                                                                                         field.Field[*time.Time]
}

func newDeliveryCols(t string) deliveryCols {
	s := func(c string) field.Field[string] { return field.Col[string](t, c) }
	return deliveryCols{
		ID: s("id"), NotificationID: s("notification_id"), TenantID: s("tenant_id"), RecipientID: s("recipient_id"), Type: s("type"),
		Channel: s("channel"), Status: s("status"), LeaseOwner: s("lease_owner"), DigestKey: s("digest_key"), FoldedInto: s("folded_into"),
		Error: s("error"), Attempts: field.Col[int](t, "attempts"), NextAt: field.Col[time.Time](t, "next_at"),
		CreatedAt: field.Col[time.Time](t, "created_at"), UpdatedAt: field.Col[time.Time](t, "updated_at"),
		LeaseUntil: field.Col[*time.Time](t, "lease_until"), SentAt: field.Col[*time.Time](t, "sent_at"),
	}
}

func (s *Store) CreateNotification(ctx context.Context, n *notify.Notification, ds []*notify.Delivery) error {
	rcpt, err := json.Marshal(n.Recipient)
	if err != nil {
		return err
	}
	data := string(n.Data)
	if data == "" {
		data = "null"
	}
	return s.InTx(ctx, func(ctx context.Context) error {
		row := &notificationRow{ID: n.ID, TenantID: n.TenantID, Type: n.Type, RecipientID: n.RecipientID, Recipient: string(rcpt),
			Data: data, Locale: n.Locale, SendAt: utc(n.SendAt), CreatedAt: utc(n.CreatedAt)}
		if n.IdempotencyKey != "" {
			k := n.IdempotencyKey
			row.IdempotencyKey = &k
			c, err := s.notifications.Count(ctx, s.notifications.Query().Where(s.n.TenantID.Eq(n.TenantID)).
				Where(s.n.RecipientID.Eq(n.RecipientID)).Where(s.n.Type.Eq(n.Type)).Where(s.n.Key.Eq(k)))
			if err != nil {
				return err
			}
			if c > 0 {
				return notify.ErrDuplicateKey
			}
		}
		if _, err := s.notifications.Insert(ctx, row); err != nil {
			if uniqueViolation(err) {
				return notify.ErrDuplicateKey
			}
			return err
		}
		for _, d := range ds {
			if _, err := s.deliveries.Insert(ctx, rowOfDelivery(d)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) NotificationByID(ctx context.Context, id string) (*notify.Notification, error) {
	r, err := s.notifications.FindOne(ctx, s.notifications.Query().Where(s.n.ID.Eq(id)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.notification(), nil
}

func (s *Store) NotificationByKey(ctx context.Context, tenantID, recipientID, typ, key string) (*notify.Notification, error) {
	r, err := s.notifications.FindOne(ctx, s.notifications.Query().Where(s.n.TenantID.Eq(tenantID)).
		Where(s.n.RecipientID.Eq(recipientID)).Where(s.n.Type.Eq(typ)).Where(s.n.Key.Eq(key)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.notification(), nil
}

func (s *Store) Deliveries(ctx context.Context, notificationID string) ([]*notify.Delivery, error) {
	rows, err := s.deliveries.Find(ctx, s.deliveries.Query().Where(s.d.NotificationID.Eq(notificationID)).OrderBy(s.d.Channel.OrderAsc()))
	if err != nil {
		return nil, err
	}
	return deliveries(rows), nil
}

func (s *Store) DeliveryByID(ctx context.Context, id string) (*notify.Delivery, error) {
	if !validID(id) {
		return nil, notify.ErrRecordNotFound
	}
	r, err := s.deliveries.FindOne(ctx, s.deliveries.Query().Where(s.d.ID.Eq(id)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.delivery(), nil
}

func (s *Store) ListDeliveries(ctx context.Context, q notify.DeliveryQuery) ([]*notify.Delivery, error) {
	qq := s.deliveries.Query().Where(s.d.TenantID.Eq(q.TenantID))
	if q.RecipientID != "" {
		qq = qq.Where(s.d.RecipientID.Eq(q.RecipientID))
	}
	if q.Status != "" {
		qq = qq.Where(s.d.Status.Eq(string(q.Status)))
	}
	if q.Channel != "" {
		qq = qq.Where(s.d.Channel.Eq(string(q.Channel)))
	}
	if q.Type != "" {
		qq = qq.Where(s.d.Type.Eq(q.Type))
	}
	if q.AfterID != "" {
		if !validID(q.AfterID) {
			return nil, nil
		}
		at := utc(q.AfterAt)
		qq = qq.Where(s.d.CreatedAt.Lt(at).Or(s.d.CreatedAt.Eq(at).And(s.d.ID.Lt(q.AfterID))))
	}
	qq = qq.OrderBy(s.d.CreatedAt.OrderDesc(), s.d.ID.OrderDesc())
	if q.Limit > 0 {
		qq = qq.Take(q.Limit)
	}
	rows, err := s.deliveries.Find(ctx, qq)
	if err != nil {
		return nil, err
	}
	return deliveries(rows), nil
}

func (s *Store) free(now time.Time) field.Pred {
	return s.d.LeaseUntil.IsNull().Or(s.d.LeaseUntil.Lte(&now))
}

// ClaimDeliveries reads due candidates, then leases each with an UPDATE
// that only succeeds while the row is still pending and free: concurrent
// claimers (other replicas) get zero rows for the ones already taken.
func (s *Store) ClaimDeliveries(ctx context.Context, owner string, now, leaseUntil time.Time, limit int) ([]*notify.Delivery, error) {
	now, leaseUntil = utc(now), utc(leaseUntil)
	free := s.free(now)
	due := s.deliveries.Query().Where(s.d.Status.Eq(string(notify.DeliveryPending))).Where(s.d.NextAt.Lte(now)).Where(free)
	rows, err := s.deliveries.Find(ctx, due.OrderBy(s.d.NextAt.OrderAsc(), s.d.CreatedAt.OrderAsc(), s.d.ID.OrderAsc()).Take(limit*4))
	if err != nil {
		return nil, err
	}
	var out []*notify.Delivery
	for i := range rows {
		if len(out) >= limit {
			break
		}
		r := &rows[i]
		n, err := s.deliveries.UpdateWhere(ctx,
			s.deliveries.Query().Where(s.d.ID.Eq(r.ID.String())).Where(s.d.Status.Eq(string(notify.DeliveryPending))).Where(free),
			s.d.LeaseOwner.Set(owner), s.d.LeaseUntil.Set(&leaseUntil))
		if err != nil {
			return out, err
		}
		if n == 1 {
			r.LeaseOwner, r.LeaseUntil = owner, &leaseUntil
			out = append(out, r.delivery())
		}
	}
	return out, nil
}

func (s *Store) FinishDelivery(ctx context.Context, id, owner string, f notify.Finish) error {
	if !validID(id) {
		return notify.ErrLeaseLost
	}
	var noLease *time.Time
	q := s.deliveries.Query().Where(s.d.ID.Eq(id)).Where(s.d.LeaseOwner.Eq(owner)).Where(s.d.LeaseUntil.IsNotNull())
	assign := []expr.Assignment{s.d.Status.Set(string(f.Status)), s.d.Attempts.Set(f.Attempts), s.d.Error.Set(f.Error),
		s.d.LeaseOwner.Set(""), s.d.LeaseUntil.Set(noLease), s.d.UpdatedAt.Set(time.Now().UTC())}
	if !f.NextAt.IsZero() {
		assign = append(assign, s.d.NextAt.Set(utc(f.NextAt)))
	}
	if f.SentAt != nil {
		assign = append(assign, s.d.SentAt.Set(utcPtr(f.SentAt)))
	}
	n, err := s.deliveries.UpdateWhere(ctx, q, assign...)
	if err != nil {
		return err
	}
	if n == 0 {
		return notify.ErrLeaseLost
	}
	return nil
}

func (s *Store) FoldDigest(ctx context.Context, into *notify.Delivery, now time.Time) ([]*notify.Delivery, error) {
	if into.DigestKey == "" || !validID(into.ID) {
		return nil, nil
	}
	now = utc(now)
	var noLease *time.Time
	_, err := s.deliveries.UpdateWhere(ctx, s.deliveries.Query().Where(s.d.DigestKey.Eq(into.DigestKey)).
		Where(s.d.Channel.Eq(string(into.Channel))).Where(s.d.Status.Eq(string(notify.DeliveryPending))).
		Where(s.d.ID.Neq(into.ID)).Where(s.free(now)),
		s.d.Status.Set(string(notify.DeliverySkipped)), s.d.FoldedInto.Set(into.ID), s.d.Error.Set("digest"),
		s.d.LeaseOwner.Set(""), s.d.LeaseUntil.Set(noLease), s.d.UpdatedAt.Set(now))
	if err != nil {
		return nil, err
	}
	rows, err := s.deliveries.Find(ctx, s.deliveries.Query().Where(s.d.FoldedInto.Eq(into.ID)).
		OrderBy(s.d.CreatedAt.OrderAsc(), s.d.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	return deliveries(rows), nil
}

func (s *Store) DigestDue(ctx context.Context, digestKey string, channel notify.ChannelName) (time.Time, bool, error) {
	rows, err := s.deliveries.Find(ctx, s.deliveries.Query().Where(s.d.DigestKey.Eq(digestKey)).Where(s.d.Channel.Eq(string(channel))).
		Where(s.d.Status.Eq(string(notify.DeliveryPending))).Where(s.d.LeaseOwner.Eq("")).OrderBy(s.d.NextAt.OrderAsc()).Take(1))
	if err != nil || len(rows) == 0 {
		return time.Time{}, false, err
	}
	return utc(rows[0].NextAt), true, nil
}

func (s *Store) Requeue(ctx context.Context, id string, now time.Time) error {
	if !validID(id) {
		return notify.ErrRecordNotFound
	}
	var noTime *time.Time
	n, err := s.deliveries.UpdateWhere(ctx, s.deliveries.Query().Where(s.d.ID.Eq(id)),
		s.d.Status.Set(string(notify.DeliveryPending)), s.d.Attempts.Set(0), s.d.NextAt.Set(utc(now)), s.d.Error.Set(""),
		s.d.FoldedInto.Set(""), s.d.LeaseOwner.Set(""), s.d.LeaseUntil.Set(noTime), s.d.SentAt.Set(noTime), s.d.UpdatedAt.Set(utc(now)))
	if err != nil {
		return err
	}
	if n == 0 {
		return notify.ErrRecordNotFound
	}
	return nil
}

// --- send slots ---

type slotRow struct {
	ID          string    `db:"id"`
	TenantID    string    `db:"tenant_id"`
	RecipientID string    `db:"recipient_id"`
	Channel     string    `db:"channel"`
	Slot        int       `db:"slot"`
	DeliveryID  string    `db:"delivery_id"`
	HeldUntil   time.Time `db:"held_until"`
}

type slotCols struct {
	ID, TenantID, RecipientID, Channel, DeliveryID field.Field[string]
	HeldUntil                                      field.Field[time.Time]
}

func newSlotCols(t string) slotCols {
	s := func(c string) field.Field[string] { return field.Col[string](t, c) }
	return slotCols{ID: s("id"), TenantID: s("tenant_id"), RecipientID: s("recipient_id"), Channel: s("channel"),
		DeliveryID: s("delivery_id"), HeldUntil: field.Col[time.Time](t, "held_until")}
}

func slotID(tenantID, recipientID string, channel notify.ChannelName, slot int) string {
	h := sha256.Sum256([]byte(tenantID + "\x00" + recipientID + "\x00" + string(channel) + "\x00" + strconv.Itoa(slot)))
	return hex.EncodeToString(h[:])
}

// TakeSendSlot reuses an expired slot with a conditional update, or
// inserts a missing one: the primary key settles concurrent inserts.
func (s *Store) TakeSendSlot(ctx context.Context, tenantID, recipientID string, channel notify.ChannelName, deliveryID string, limit int,
	now, until time.Time) (bool, error) {
	now, until = utc(now), utc(until)
	rows, err := s.slots.Find(ctx, s.slots.Query().Where(s.r.TenantID.Eq(tenantID)).Where(s.r.RecipientID.Eq(recipientID)).
		Where(s.r.Channel.Eq(string(channel))))
	if err != nil {
		return false, err
	}
	have := map[int]bool{}
	for _, r := range rows {
		have[r.Slot] = true
		if r.Slot >= limit || r.HeldUntil.After(now) {
			continue
		}
		n, err := s.slots.UpdateWhere(ctx, s.slots.Query().Where(s.r.ID.Eq(r.ID)).Where(s.r.HeldUntil.Lte(now)),
			s.r.DeliveryID.Set(deliveryID), s.r.HeldUntil.Set(until))
		if err != nil {
			return false, err
		}
		if n == 1 {
			return true, nil
		}
	}
	for slot := range limit {
		if have[slot] {
			continue
		}
		_, err := s.slots.Insert(ctx, &slotRow{ID: slotID(tenantID, recipientID, channel, slot), TenantID: tenantID,
			RecipientID: recipientID, Channel: string(channel), Slot: slot, DeliveryID: deliveryID, HeldUntil: until})
		if err == nil {
			return true, nil
		}
		if !uniqueViolation(err) {
			return false, err
		}
	}
	return false, nil
}

func (s *Store) ReleaseSendSlot(ctx context.Context, deliveryID string, now time.Time) error {
	now = utc(now)
	_, err := s.slots.UpdateWhere(ctx, s.slots.Query().Where(s.r.DeliveryID.Eq(deliveryID)).Where(s.r.HeldUntil.Gt(now)),
		s.r.HeldUntil.Set(now))
	return err
}

func (s *Store) Pending(ctx context.Context) (int, error) {
	return s.deliveries.Count(ctx, s.deliveries.Query().Where(s.d.Status.Eq(string(notify.DeliveryPending))))
}

// --- feed ---

type feedRow struct {
	ID             nitrouuid.UUID `db:"id"`
	TenantID       string         `db:"tenant_id"`
	RecipientID    string         `db:"recipient_id"`
	NotificationID string         `db:"notification_id"`
	Type           string         `db:"type"`
	Title          string         `db:"title"`
	Body           string         `db:"body"`
	URL            string         `db:"url"`
	Data           string         `db:"data"`
	ReadAt         *time.Time     `db:"read_at"`
	ArchivedAt     *time.Time     `db:"archived_at"`
	CreatedAt      time.Time      `db:"created_at"`
}

func (r *feedRow) item() *notify.FeedItem {
	it := &notify.FeedItem{ID: r.ID.String(), TenantID: r.TenantID, RecipientID: r.RecipientID, NotificationID: r.NotificationID,
		Type: r.Type, Title: r.Title, Body: r.Body, URL: r.URL, ReadAt: utcPtr(r.ReadAt), ArchivedAt: utcPtr(r.ArchivedAt), CreatedAt: utc(r.CreatedAt)}
	if r.Data != "" {
		it.Data = json.RawMessage(r.Data)
	}
	return it
}

type feedCols struct {
	ID, TenantID, RecipientID field.Field[string]
	ReadAt, ArchivedAt        field.Field[*time.Time]
	CreatedAt                 field.Field[time.Time]
}

func newFeedCols(t string) feedCols {
	s := func(c string) field.Field[string] { return field.Col[string](t, c) }
	return feedCols{ID: s("id"), TenantID: s("tenant_id"), RecipientID: s("recipient_id"),
		ReadAt: field.Col[*time.Time](t, "read_at"), ArchivedAt: field.Col[*time.Time](t, "archived_at"),
		CreatedAt: field.Col[time.Time](t, "created_at")}
}

func (s *Store) AddFeedItem(ctx context.Context, it *notify.FeedItem) error {
	_, err := s.feed.Insert(ctx, &feedRow{ID: uid(it.ID), TenantID: it.TenantID, RecipientID: it.RecipientID, NotificationID: it.NotificationID,
		Type: it.Type, Title: it.Title, Body: it.Body, URL: it.URL, Data: string(it.Data), ReadAt: utcPtr(it.ReadAt),
		ArchivedAt: utcPtr(it.ArchivedAt), CreatedAt: utc(it.CreatedAt)})
	return err
}

func (s *Store) mine(tenantID, recipientID string) field.Pred {
	return s.f.TenantID.Eq(tenantID).And(s.f.RecipientID.Eq(recipientID)).And(s.f.ArchivedAt.IsNull())
}

func (s *Store) FeedItems(ctx context.Context, q notify.FeedQuery) ([]*notify.FeedItem, error) {
	qq := s.feed.Query().Where(s.mine(q.TenantID, q.RecipientID))
	if q.UnreadOnly {
		qq = qq.Where(s.f.ReadAt.IsNull())
	}
	if q.AfterID != "" {
		if !validID(q.AfterID) {
			return nil, nil
		}
		at := utc(q.AfterAt)
		qq = qq.Where(s.f.CreatedAt.Lt(at).Or(s.f.CreatedAt.Eq(at).And(s.f.ID.Lt(q.AfterID))))
	}
	qq = qq.OrderBy(s.f.CreatedAt.OrderDesc(), s.f.ID.OrderDesc())
	if q.Limit > 0 {
		qq = qq.Take(q.Limit)
	}
	rows, err := s.feed.Find(ctx, qq)
	if err != nil {
		return nil, err
	}
	out := make([]*notify.FeedItem, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].item())
	}
	return out, nil
}

func (s *Store) UnreadCount(ctx context.Context, tenantID, recipientID string) (int, error) {
	return s.feed.Count(ctx, s.feed.Query().Where(s.mine(tenantID, recipientID)).Where(s.f.ReadAt.IsNull()))
}

func (s *Store) MarkRead(ctx context.Context, tenantID, recipientID, id string, now time.Time) error {
	if !validID(id) {
		return notify.ErrRecordNotFound
	}
	now = utc(now)
	n, err := s.feed.UpdateWhere(ctx, s.feed.Query().Where(s.mine(tenantID, recipientID)).Where(s.f.ID.Eq(id)).Where(s.f.ReadAt.IsNull()),
		s.f.ReadAt.Set(&now))
	if err != nil || n > 0 {
		return err
	}
	c, err := s.feed.Count(ctx, s.feed.Query().Where(s.mine(tenantID, recipientID)).Where(s.f.ID.Eq(id)))
	if err == nil && c == 0 {
		err = notify.ErrRecordNotFound
	}
	return err
}

func (s *Store) MarkAllRead(ctx context.Context, tenantID, recipientID string, now time.Time) (int, error) {
	now = utc(now)
	n, err := s.feed.UpdateWhere(ctx, s.feed.Query().Where(s.mine(tenantID, recipientID)).Where(s.f.ReadAt.IsNull()), s.f.ReadAt.Set(&now))
	return int(n), err
}

func (s *Store) ArchiveFeedItem(ctx context.Context, tenantID, recipientID, id string, now time.Time) error {
	if !validID(id) {
		return notify.ErrRecordNotFound
	}
	now = utc(now)
	n, err := s.feed.UpdateWhere(ctx, s.feed.Query().Where(s.mine(tenantID, recipientID)).Where(s.f.ID.Eq(id)), s.f.ArchivedAt.Set(&now))
	if err == nil && n == 0 {
		err = notify.ErrRecordNotFound
	}
	return err
}

// --- preferences ---

type prefRow struct {
	TenantID    string `db:"tenant_id"`
	RecipientID string `db:"recipient_id"`
	Category    string `db:"category"`
	Channel     string `db:"channel"`
	Enabled     int    `db:"enabled"`
}

type prefCols struct {
	TenantID, RecipientID, Category, Channel field.Field[string]
	Enabled                                  field.Field[int]
}

func newPrefCols(t string) prefCols {
	s := func(c string) field.Field[string] { return field.Col[string](t, c) }
	return prefCols{TenantID: s("tenant_id"), RecipientID: s("recipient_id"), Category: s("category"), Channel: s("channel"),
		Enabled: field.Col[int](t, "enabled")}
}

func (s *Store) Preferences(ctx context.Context, tenantID, recipientID string) ([]notify.Preference, error) {
	rows, err := s.prefs.Find(ctx, s.prefs.Query().Where(s.p.TenantID.Eq(tenantID)).Where(s.p.RecipientID.Eq(recipientID)).
		OrderBy(s.p.Category.OrderAsc(), s.p.Channel.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]notify.Preference, 0, len(rows))
	for _, r := range rows {
		out = append(out, notify.Preference{TenantID: r.TenantID, RecipientID: r.RecipientID, Category: r.Category,
			Channel: notify.ChannelName(r.Channel), Enabled: r.Enabled != 0})
	}
	return out, nil
}

// SetPreferences updates each row, inserting the missing ones; a
// concurrent insert of the same row is retried as an update.
func (s *Store) SetPreferences(ctx context.Context, tenantID, recipientID string, prefs []notify.Preference) error {
	return s.InTx(ctx, func(ctx context.Context) error {
		for _, p := range prefs {
			en := 0
			if p.Enabled {
				en = 1
			}
			q := s.prefs.Query().Where(s.p.TenantID.Eq(tenantID)).Where(s.p.RecipientID.Eq(recipientID)).
				Where(s.p.Category.Eq(p.Category)).Where(s.p.Channel.Eq(string(p.Channel)))
			n, err := s.prefs.UpdateWhere(ctx, q, s.p.Enabled.Set(en))
			if err != nil {
				return err
			}
			if n > 0 {
				continue
			}
			_, err = s.prefs.Insert(ctx, &prefRow{TenantID: tenantID, RecipientID: recipientID, Category: p.Category, Channel: string(p.Channel), Enabled: en})
			if uniqueViolation(err) {
				_, err = s.prefs.UpdateWhere(ctx, q, s.p.Enabled.Set(en))
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// --- chat targets ---

type chatRow struct {
	ID          nitrouuid.UUID `db:"id"`
	TenantID    string         `db:"tenant_id"`
	Kind        string         `db:"kind"`
	URL         string         `db:"url"`
	Description string         `db:"description"`
	Categories  string         `db:"categories"`
	CreatedAt   time.Time      `db:"created_at"`
}

type chatCols struct {
	ID, TenantID field.Field[string]
	CreatedAt    field.Field[time.Time]
}

func newChatCols(t string) chatCols {
	return chatCols{ID: field.Col[string](t, "id"), TenantID: field.Col[string](t, "tenant_id"), CreatedAt: field.Col[time.Time](t, "created_at")}
}

func (s *Store) CreateChatTarget(ctx context.Context, t *notify.ChatTarget) error {
	_, err := s.chats.Insert(ctx, &chatRow{ID: uid(t.ID), TenantID: t.TenantID, Kind: t.Kind, URL: t.URL, Description: t.Description,
		Categories: strings.Join(t.Categories, " "), CreatedAt: utc(t.CreatedAt)})
	return err
}

func (s *Store) ChatTargets(ctx context.Context, tenantID string) ([]*notify.ChatTarget, error) {
	rows, err := s.chats.Find(ctx, s.chats.Query().Where(s.c.TenantID.Eq(tenantID)).OrderBy(s.c.CreatedAt.OrderAsc(), s.c.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]*notify.ChatTarget, 0, len(rows))
	for _, r := range rows {
		cats := []string{}
		if r.Categories != "" {
			cats = strings.Split(r.Categories, " ")
		}
		out = append(out, &notify.ChatTarget{ID: r.ID.String(), TenantID: r.TenantID, Kind: r.Kind, URL: r.URL,
			Description: r.Description, Categories: cats, CreatedAt: utc(r.CreatedAt)})
	}
	return out, nil
}

func (s *Store) DeleteChatTarget(ctx context.Context, tenantID, id string) error {
	if !validID(id) {
		return notify.ErrRecordNotFound
	}
	n, err := s.chats.DeleteWhere(ctx, s.chats.Query().Where(s.c.TenantID.Eq(tenantID)).Where(s.c.ID.Eq(id)))
	if err == nil && n == 0 {
		err = notify.ErrRecordNotFound
	}
	return err
}

// --- devices ---

type deviceRow struct {
	ID          nitrouuid.UUID `db:"id"`
	TenantID    string         `db:"tenant_id"`
	RecipientID string         `db:"recipient_id"`
	Kind        string         `db:"kind"`
	Token       string         `db:"token"`
	TokenHash   string         `db:"token_hash"`
	CreatedAt   time.Time      `db:"created_at"`
	LastSeenAt  time.Time      `db:"last_seen_at"`
}

func (r *deviceRow) device() *notify.Device {
	return &notify.Device{ID: r.ID.String(), TenantID: r.TenantID, RecipientID: r.RecipientID, Kind: r.Kind, Token: r.Token,
		TokenHash: r.TokenHash, CreatedAt: utc(r.CreatedAt), LastSeenAt: utc(r.LastSeenAt)}
}

type deviceCols struct {
	ID, TenantID, RecipientID, Kind, Token, TokenHash field.Field[string]
	LastSeenAt                                        field.Field[time.Time]
}

func newDeviceCols(t string) deviceCols {
	s := func(c string) field.Field[string] { return field.Col[string](t, c) }
	return deviceCols{ID: s("id"), TenantID: s("tenant_id"), RecipientID: s("recipient_id"), Kind: s("kind"), Token: s("token"),
		TokenHash: s("token_hash"), LastSeenAt: field.Col[time.Time](t, "last_seen_at")}
}

// SaveDevice updates the row with the same tenant, recipient, kind and
// token hash, or inserts one; a concurrent insert is retried as an update.
func (s *Store) SaveDevice(ctx context.Context, d *notify.Device) (*notify.Device, error) {
	var out *notify.Device
	err := s.InTx(ctx, func(ctx context.Context) error {
		q := s.devices.Query().Where(s.v.TenantID.Eq(d.TenantID)).Where(s.v.RecipientID.Eq(d.RecipientID)).
			Where(s.v.Kind.Eq(d.Kind)).Where(s.v.TokenHash.Eq(d.TokenHash))
		update := func() (bool, error) {
			n, err := s.devices.UpdateWhere(ctx, q, s.v.Token.Set(d.Token), s.v.LastSeenAt.Set(utc(d.LastSeenAt)))
			if err != nil || n == 0 {
				return false, err
			}
			r, err := s.devices.FindOne(ctx, q)
			if err != nil {
				return false, err
			}
			out = r.device()
			return true, nil
		}
		if ok, err := update(); ok || err != nil {
			return err
		}
		_, err := s.devices.Insert(ctx, &deviceRow{ID: uid(d.ID), TenantID: d.TenantID, RecipientID: d.RecipientID, Kind: d.Kind,
			Token: d.Token, TokenHash: d.TokenHash, CreatedAt: utc(d.CreatedAt), LastSeenAt: utc(d.LastSeenAt)})
		if uniqueViolation(err) {
			_, err = update()
			return err
		}
		if err != nil {
			return err
		}
		c := *d
		out = &c
		return nil
	})
	return out, err
}

func (s *Store) Devices(ctx context.Context, tenantID, recipientID string) ([]*notify.Device, error) {
	rows, err := s.devices.Find(ctx, s.devices.Query().Where(s.v.TenantID.Eq(tenantID)).Where(s.v.RecipientID.Eq(recipientID)).
		OrderBy(s.v.LastSeenAt.OrderDesc(), s.v.ID.OrderDesc()))
	if err != nil {
		return nil, err
	}
	out := make([]*notify.Device, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].device())
	}
	return out, nil
}

func (s *Store) DeleteDevice(ctx context.Context, tenantID, recipientID, id string) error {
	if !validID(id) {
		return notify.ErrRecordNotFound
	}
	n, err := s.devices.DeleteWhere(ctx, s.devices.Query().Where(s.v.TenantID.Eq(tenantID)).Where(s.v.RecipientID.Eq(recipientID)).Where(s.v.ID.Eq(id)))
	if err == nil && n == 0 {
		err = notify.ErrRecordNotFound
	}
	return err
}

// --- retention ---

// purgeBatch bounds the ids deleted per statement.
const purgeBatch = 500

// Purge walks old notifications oldest first, in batches, and deletes
// those without a pending delivery (with their deliveries); then the old
// feed items.
func (s *Store) Purge(ctx context.Context, before time.Time) (int, error) {
	before = utc(before)
	total := 0
	var afterAt time.Time
	afterID := ""
	for {
		q := s.notifications.Query().Where(s.n.CreatedAt.Lt(before))
		if afterID != "" {
			q = q.Where(s.n.CreatedAt.Gt(afterAt).Or(s.n.CreatedAt.Eq(afterAt).And(s.n.ID.Gt(afterID))))
		}
		rows, err := s.notifications.Find(ctx, q.OrderBy(s.n.CreatedAt.OrderAsc(), s.n.ID.OrderAsc()).Take(purgeBatch))
		if err != nil {
			return total, err
		}
		if len(rows) == 0 {
			break
		}
		last := rows[len(rows)-1]
		afterAt, afterID = utc(last.CreatedAt), last.ID
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		busy, err := s.deliveries.Find(ctx, s.deliveries.Query().Where(s.d.NotificationID.In(ids...)).
			Where(s.d.Status.Eq(string(notify.DeliveryPending))))
		if err != nil {
			return total, err
		}
		skip := map[string]bool{}
		for _, d := range busy {
			skip[d.NotificationID] = true
		}
		var del []string
		for _, id := range ids {
			if !skip[id] {
				del = append(del, id)
			}
		}
		if len(del) > 0 {
			err = s.InTx(ctx, func(ctx context.Context) error {
				if _, err := s.deliveries.DeleteWhere(ctx, s.deliveries.Query().Where(s.d.NotificationID.In(del...))); err != nil {
					return err
				}
				_, err := s.notifications.DeleteWhere(ctx, s.notifications.Query().Where(s.n.ID.In(del...)))
				return err
			})
			if err != nil {
				return total, err
			}
			total += len(del)
		}
		if len(rows) < purgeBatch {
			break
		}
	}
	n, err := s.feed.DeleteWhere(ctx, s.feed.Query().Where(s.f.CreatedAt.Lt(before)))
	return total + int(n), err
}
