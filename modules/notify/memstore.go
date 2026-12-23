package notify

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// MemoryStore keeps everything in memory: development and tests. Data is
// lost on restart and replicas do not share it.
type MemoryStore struct {
	mu            sync.Mutex
	notifications map[string]*Notification
	keys          map[string]string // tenant\x00recipient\x00type\x00key → id
	deliveries    map[string]*Delivery
	feed          map[string]*FeedItem
	prefs         map[string]Preference // tenant\x00recipient\x00category\x00channel
	chats         map[string]*ChatTarget
	devices       map[string]*Device
	slots         map[string][]sendSlot // tenant\x00recipient\x00channel
}

type sendSlot struct {
	delivery string
	until    time.Time
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{notifications: map[string]*Notification{}, keys: map[string]string{}, deliveries: map[string]*Delivery{},
		feed: map[string]*FeedItem{}, prefs: map[string]Preference{}, chats: map[string]*ChatTarget{},
		devices: map[string]*Device{}, slots: map[string][]sendSlot{}}
}

type memTxKey struct{}

type memTx struct{ undo []func() }

func (m *MemoryStore) txOf(ctx context.Context) *memTx {
	t, _ := ctx.Value(memTxKey{}).(*memTx)
	return t
}

// record registers how to undo a change made under m.mu.
func (m *MemoryStore) record(ctx context.Context, fn func()) {
	if t := m.txOf(ctx); t != nil {
		t.undo = append(t.undo, fn)
	}
}

// InTx implements Store. Inside a transaction of another Transactor (the
// app's database), the changes are undone if that transaction rolls back.
func (m *MemoryStore) InTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if m.txOf(ctx) != nil {
		return fn(ctx)
	}
	outer := ctx
	ctx, scope, owner := domain.BeginTxScope(ctx)
	tx := &memTx{}
	ctx = context.WithValue(ctx, memTxKey{}, tx)
	defer func() {
		if p := recover(); p != nil {
			m.rollback(tx)
			if owner {
				scope.Rollback(outer)
			}
			panic(p)
		}
	}()
	if err = fn(ctx); err != nil {
		m.rollback(tx)
		if owner {
			scope.Rollback(outer)
		}
		return err
	}
	if owner {
		scope.Commit(outer)
	} else {
		domain.AfterRollback(ctx, func(context.Context) { m.rollback(tx) })
	}
	return nil
}

func (m *MemoryStore) rollback(tx *memTx) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(tx.undo) - 1; i >= 0; i-- {
		tx.undo[i]()
	}
	tx.undo = nil
}

func cloneN(n *Notification) *Notification {
	c := *n
	c.Data = slices.Clone(n.Data)
	return &c
}

func cloneD(d *Delivery) *Delivery {
	c := *d
	if d.LeaseUntil != nil {
		t := *d.LeaseUntil
		c.LeaseUntil = &t
	}
	if d.SentAt != nil {
		t := *d.SentAt
		c.SentAt = &t
	}
	return &c
}

func cloneF(f *FeedItem) *FeedItem {
	c := *f
	c.Data = slices.Clone(f.Data)
	if f.ReadAt != nil {
		t := *f.ReadAt
		c.ReadAt = &t
	}
	if f.ArchivedAt != nil {
		t := *f.ArchivedAt
		c.ArchivedAt = &t
	}
	return &c
}

// restoreD returns an undo that puts d's current state back.
func (m *MemoryStore) restoreD(d *Delivery) func() {
	old := cloneD(d)
	return func() { m.deliveries[old.ID] = old }
}

func ntfKey(tenantID, recipientID, typ, key string) string {
	return tenantID + "\x00" + recipientID + "\x00" + typ + "\x00" + key
}

func (m *MemoryStore) CreateNotification(ctx context.Context, n *Notification, ds []*Delivery) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := ""
	if n.IdempotencyKey != "" {
		k = ntfKey(n.TenantID, n.RecipientID, n.Type, n.IdempotencyKey)
		if _, dup := m.keys[k]; dup {
			return ErrDuplicateKey
		}
		m.keys[k] = n.ID
	}
	m.notifications[n.ID] = cloneN(n)
	for _, d := range ds {
		m.deliveries[d.ID] = cloneD(d)
	}
	m.record(ctx, func() {
		delete(m.notifications, n.ID)
		if k != "" {
			delete(m.keys, k)
		}
		for _, d := range ds {
			delete(m.deliveries, d.ID)
		}
	})
	return nil
}

func (m *MemoryStore) NotificationByID(_ context.Context, id string) (*Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.notifications[id]
	if !ok {
		return nil, ErrRecordNotFound
	}
	return cloneN(n), nil
}

func (m *MemoryStore) NotificationByKey(_ context.Context, tenantID, recipientID, typ, key string) (*Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.keys[ntfKey(tenantID, recipientID, typ, key)]
	if !ok {
		return nil, ErrRecordNotFound
	}
	return cloneN(m.notifications[id]), nil
}

func newestFirst[T any](list []T, at func(T) time.Time, id func(T) string) {
	sort.Slice(list, func(i, j int) bool {
		a, b := at(list[i]), at(list[j])
		if !a.Equal(b) {
			return a.After(b)
		}
		return id(list[i]) > id(list[j])
	})
}

// older reports whether (at, id) comes after the cursor in newest-first
// order.
func older(at time.Time, id string, afterAt time.Time, afterID string) bool {
	if afterAt.IsZero() {
		return true
	}
	return at.Before(afterAt) || (at.Equal(afterAt) && id < afterID)
}

func (m *MemoryStore) Deliveries(_ context.Context, notificationID string) ([]*Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Delivery
	for _, d := range m.deliveries {
		if d.NotificationID == notificationID {
			out = append(out, cloneD(d))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
}

func (m *MemoryStore) DeliveryByID(_ context.Context, id string) (*Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[id]
	if !ok {
		return nil, ErrRecordNotFound
	}
	return cloneD(d), nil
}

func (m *MemoryStore) ListDeliveries(_ context.Context, q DeliveryQuery) ([]*Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Delivery
	for _, d := range m.deliveries {
		if d.TenantID != q.TenantID || (q.RecipientID != "" && d.RecipientID != q.RecipientID) ||
			(q.Status != "" && d.Status != q.Status) || (q.Channel != "" && d.Channel != q.Channel) ||
			(q.Type != "" && d.Type != q.Type) || !older(d.CreatedAt, d.ID, q.AfterAt, q.AfterID) {
			continue
		}
		out = append(out, cloneD(d))
	}
	newestFirst(out, func(d *Delivery) time.Time { return d.CreatedAt }, func(d *Delivery) string { return d.ID })
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (m *MemoryStore) ClaimDeliveries(ctx context.Context, owner string, now, leaseUntil time.Time, limit int) ([]*Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []*Delivery
	for _, d := range m.deliveries {
		if d.Status == DeliveryPending && !d.NextAt.After(now) && (d.LeaseUntil == nil || !d.LeaseUntil.After(now)) {
			due = append(due, d)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if !due[i].NextAt.Equal(due[j].NextAt) {
			return due[i].NextAt.Before(due[j].NextAt)
		}
		return due[i].ID < due[j].ID
	})
	if limit > 0 && len(due) > limit {
		due = due[:limit]
	}
	out := make([]*Delivery, 0, len(due))
	for _, d := range due {
		m.record(ctx, m.restoreD(d))
		u := leaseUntil
		d.LeaseOwner, d.LeaseUntil = owner, &u
		out = append(out, cloneD(d))
	}
	return out, nil
}

func (m *MemoryStore) FinishDelivery(ctx context.Context, id, owner string, f Finish) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[id]
	if !ok || d.LeaseOwner != owner || d.LeaseUntil == nil {
		return ErrLeaseLost
	}
	m.record(ctx, m.restoreD(d))
	d.Status, d.Attempts, d.Error = f.Status, f.Attempts, f.Error
	if !f.NextAt.IsZero() {
		d.NextAt = f.NextAt
	}
	if f.SentAt != nil {
		t := *f.SentAt
		d.SentAt = &t
	}
	d.LeaseOwner, d.LeaseUntil = "", nil
	d.UpdatedAt = time.Now().UTC()
	return nil
}

func (m *MemoryStore) FoldDigest(ctx context.Context, into *Delivery, now time.Time) ([]*Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Delivery
	for _, d := range m.deliveries {
		if d.ID == into.ID || d.DigestKey != into.DigestKey || d.Channel != into.Channel {
			continue
		}
		if d.Status == DeliveryPending && (d.LeaseUntil == nil || !d.LeaseUntil.After(now)) {
			m.record(ctx, m.restoreD(d))
			d.Status, d.FoldedInto, d.Error, d.UpdatedAt = DeliverySkipped, into.ID, "digest", now
			d.LeaseOwner, d.LeaseUntil = "", nil
		}
		if d.FoldedInto == into.ID {
			out = append(out, cloneD(d))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *MemoryStore) DigestDue(_ context.Context, digestKey string, channel ChannelName) (time.Time, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due time.Time
	found := false
	for _, d := range m.deliveries {
		if d.DigestKey == digestKey && d.Channel == channel && d.Status == DeliveryPending && d.LeaseOwner == "" && (!found || d.NextAt.Before(due)) {
			due, found = d.NextAt, true
		}
	}
	return due, found, nil
}

func (m *MemoryStore) Requeue(ctx context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[id]
	if !ok {
		return ErrRecordNotFound
	}
	m.record(ctx, m.restoreD(d))
	d.Status, d.Attempts, d.NextAt, d.Error, d.FoldedInto = DeliveryPending, 0, now, "", ""
	d.LeaseOwner, d.LeaseUntil, d.SentAt, d.UpdatedAt = "", nil, nil, now
	return nil
}

func (m *MemoryStore) TakeSendSlot(_ context.Context, tenantID, recipientID string, channel ChannelName, deliveryID string, limit int,
	now, until time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := tenantID + "\x00" + recipientID + "\x00" + string(channel)
	slots := m.slots[key]
	for i := range slots {
		if i < limit && !slots[i].until.After(now) {
			slots[i] = sendSlot{delivery: deliveryID, until: until}
			return true, nil
		}
	}
	if len(slots) < limit {
		m.slots[key] = append(slots, sendSlot{delivery: deliveryID, until: until})
		return true, nil
	}
	return false, nil
}

func (m *MemoryStore) ReleaseSendSlot(_ context.Context, deliveryID string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, slots := range m.slots {
		for i := range slots {
			if slots[i].delivery == deliveryID && slots[i].until.After(now) {
				slots[i].until = now
			}
		}
	}
	return nil
}

func (m *MemoryStore) Pending(context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, d := range m.deliveries {
		if d.Status == DeliveryPending {
			n++
		}
	}
	return n, nil
}

func (m *MemoryStore) AddFeedItem(ctx context.Context, item *FeedItem) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.feed[item.ID] = cloneF(item)
	m.record(ctx, func() { delete(m.feed, item.ID) })
	return nil
}

func (m *MemoryStore) FeedItems(_ context.Context, q FeedQuery) ([]*FeedItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*FeedItem
	for _, f := range m.feed {
		if f.TenantID != q.TenantID || f.RecipientID != q.RecipientID || f.ArchivedAt != nil ||
			(q.UnreadOnly && f.ReadAt != nil) || !older(f.CreatedAt, f.ID, q.AfterAt, q.AfterID) {
			continue
		}
		out = append(out, cloneF(f))
	}
	newestFirst(out, func(f *FeedItem) time.Time { return f.CreatedAt }, func(f *FeedItem) string { return f.ID })
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (m *MemoryStore) UnreadCount(_ context.Context, tenantID, recipientID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, f := range m.feed {
		if f.TenantID == tenantID && f.RecipientID == recipientID && f.ReadAt == nil && f.ArchivedAt == nil {
			n++
		}
	}
	return n, nil
}

func (m *MemoryStore) feedItem(tenantID, recipientID, id string) (*FeedItem, bool) {
	f, ok := m.feed[id]
	if !ok || f.TenantID != tenantID || f.RecipientID != recipientID || f.ArchivedAt != nil {
		return nil, false
	}
	return f, true
}

func (m *MemoryStore) MarkRead(ctx context.Context, tenantID, recipientID, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.feedItem(tenantID, recipientID, id)
	if !ok {
		return ErrRecordNotFound
	}
	if f.ReadAt == nil {
		old := cloneF(f)
		m.record(ctx, func() { m.feed[id] = old })
		t := now
		f.ReadAt = &t
	}
	return nil
}

func (m *MemoryStore) MarkAllRead(ctx context.Context, tenantID, recipientID string, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, f := range m.feed {
		if f.TenantID == tenantID && f.RecipientID == recipientID && f.ReadAt == nil && f.ArchivedAt == nil {
			old := cloneF(f)
			m.record(ctx, func() { m.feed[id] = old })
			t := now
			f.ReadAt = &t
			n++
		}
	}
	return n, nil
}

func (m *MemoryStore) ArchiveFeedItem(ctx context.Context, tenantID, recipientID, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.feedItem(tenantID, recipientID, id)
	if !ok {
		return ErrRecordNotFound
	}
	old := cloneF(f)
	m.record(ctx, func() { m.feed[id] = old })
	t := now
	f.ArchivedAt = &t
	return nil
}

func prefKey(tenantID, recipientID, category string, ch ChannelName) string {
	return tenantID + "\x00" + recipientID + "\x00" + category + "\x00" + string(ch)
}

func (m *MemoryStore) Preferences(_ context.Context, tenantID, recipientID string) ([]Preference, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Preference
	for _, p := range m.prefs {
		if p.TenantID == tenantID && p.RecipientID == recipientID {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Channel < out[j].Channel
	})
	return out, nil
}

func (m *MemoryStore) SetPreferences(ctx context.Context, tenantID, recipientID string, prefs []Preference) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range prefs {
		p.TenantID, p.RecipientID = tenantID, recipientID
		k := prefKey(tenantID, recipientID, p.Category, p.Channel)
		old, had := m.prefs[k]
		m.prefs[k] = p
		m.record(ctx, func() {
			if had {
				m.prefs[k] = old
			} else {
				delete(m.prefs, k)
			}
		})
	}
	return nil
}

func cloneC(c *ChatTarget) *ChatTarget {
	x := *c
	x.Categories = slices.Clone(c.Categories)
	return &x
}

func (m *MemoryStore) CreateChatTarget(ctx context.Context, t *ChatTarget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.chats[t.ID] = cloneC(t)
	m.record(ctx, func() { delete(m.chats, t.ID) })
	return nil
}

func (m *MemoryStore) ChatTargets(_ context.Context, tenantID string) ([]*ChatTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*ChatTarget
	for _, c := range m.chats {
		if c.TenantID == tenantID {
			out = append(out, cloneC(c))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *MemoryStore) DeleteChatTarget(ctx context.Context, tenantID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.chats[id]
	if !ok || c.TenantID != tenantID {
		return ErrRecordNotFound
	}
	delete(m.chats, id)
	m.record(ctx, func() { m.chats[id] = c })
	return nil
}

func (m *MemoryStore) Purge(ctx context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, nt := range m.notifications {
		if !nt.CreatedAt.Before(before) {
			continue
		}
		pending := false
		for _, d := range m.deliveries {
			if d.NotificationID == id && d.Status == DeliveryPending {
				pending = true
			}
		}
		if pending {
			continue // never drop work still on its way
		}
		for did, d := range m.deliveries {
			if d.NotificationID == id {
				delete(m.deliveries, did)
			}
		}
		if nt.IdempotencyKey != "" {
			delete(m.keys, ntfKey(nt.TenantID, nt.RecipientID, nt.Type, nt.IdempotencyKey))
		}
		delete(m.notifications, id)
		n++
	}
	for id, f := range m.feed {
		if f.CreatedAt.Before(before) {
			delete(m.feed, id)
			n++
		}
	}
	_ = ctx
	return n, nil
}

func (m *MemoryStore) SaveDevice(ctx context.Context, d *Device) (*Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.devices {
		if x.TenantID == d.TenantID && x.RecipientID == d.RecipientID && x.Kind == d.Kind && x.TokenHash == d.TokenHash {
			old := *x
			m.record(ctx, func() { *x = old })
			x.LastSeenAt, x.Token = d.LastSeenAt, d.Token
			c := *x
			return &c, nil
		}
	}
	c := *d
	m.devices[d.ID] = &c
	m.record(ctx, func() { delete(m.devices, d.ID) })
	out := c
	return &out, nil
}

func (m *MemoryStore) Devices(_ context.Context, tenantID, recipientID string) ([]*Device, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Device
	for _, d := range m.devices {
		if d.TenantID == tenantID && d.RecipientID == recipientID {
			c := *d
			out = append(out, &c)
		}
	}
	newestFirst(out, func(d *Device) time.Time { return d.LastSeenAt }, func(d *Device) string { return d.ID })
	return out, nil
}

func (m *MemoryStore) DeleteDevice(ctx context.Context, tenantID, recipientID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.devices[id]
	if !ok || d.TenantID != tenantID || d.RecipientID != recipientID {
		return ErrRecordNotFound
	}
	delete(m.devices, id)
	m.record(ctx, func() { m.devices[id] = d })
	return nil
}

var _ Store = (*MemoryStore)(nil)
