package webhooks

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// maxSeen bounds the remembered inbound ids of a MemoryStore.
const maxSeen = 1_000_000

var errSeenFull = errors.New("webhooks: too many remembered webhook ids")

// MemoryStore keeps everything in memory: development and tests. Messages
// are lost on restart and replicas do not share it.
type MemoryStore struct {
	mu         sync.Mutex
	endpoints  map[string]*Endpoint
	messages   map[string]*Message
	keys       map[string]string // tenant\x00key → message id
	deliveries map[string]*Delivery
	attempts   []*Attempt
	seen       map[string]time.Time
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{endpoints: map[string]*Endpoint{}, messages: map[string]*Message{}, keys: map[string]string{},
		deliveries: map[string]*Delivery{}, seen: map[string]time.Time{}}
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

func (m *MemoryStore) CreateEndpoint(ctx context.Context, e *Endpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.endpoints[e.ID] = e.clone()
	m.record(ctx, func() { delete(m.endpoints, e.ID) })
	return nil
}

func (m *MemoryStore) EndpointByID(_ context.Context, id string) (*Endpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.endpoints[id]
	if !ok {
		return nil, ErrRecordNotFound
	}
	return e.clone(), nil
}

func (m *MemoryStore) Endpoints(_ context.Context, tenantID string) ([]*Endpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Endpoint
	for _, e := range m.endpoints {
		if e.TenantID == tenantID {
			out = append(out, e.clone())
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

func (m *MemoryStore) UpdateEndpoint(ctx context.Context, e *Endpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.endpoints[e.ID]
	if !ok {
		return ErrRecordNotFound
	}
	m.endpoints[e.ID] = e.clone()
	m.record(ctx, func() { m.endpoints[e.ID] = old })
	return nil
}

func (m *MemoryStore) DeleteEndpoint(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.endpoints[id]
	if !ok {
		return ErrRecordNotFound
	}
	delete(m.endpoints, id)
	var ds []*Delivery
	for k, d := range m.deliveries {
		if d.EndpointID == id {
			ds = append(ds, d)
			delete(m.deliveries, k)
		}
	}
	oldAttempts := m.attempts
	m.attempts = slices.DeleteFunc(slices.Clone(m.attempts), func(a *Attempt) bool { return a.EndpointID == id })
	m.record(ctx, func() {
		m.endpoints[id] = old
		for _, d := range ds {
			m.deliveries[d.ID] = d
		}
		m.attempts = oldAttempts
	})
	return nil
}

func (m *MemoryStore) SetEndpointFailing(ctx context.Context, id string, since *time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.endpoints[id]
	if !ok {
		return ErrRecordNotFound
	}
	if since != nil && e.FailingSince != nil {
		return nil
	}
	old := e.clone()
	c := e.clone()
	c.FailingSince = timePtr(since)
	m.endpoints[id] = c
	m.record(ctx, func() { m.endpoints[id] = old })
	return nil
}

func (m *MemoryStore) DisableEndpoint(ctx context.Context, id, reason string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.endpoints[id]
	if !ok {
		return false, ErrRecordNotFound
	}
	if e.Status != EndpointActive {
		return false, nil
	}
	old := e.clone()
	c := e.clone()
	c.Status, c.DisabledReason, c.UpdatedAt = EndpointDisabled, reason, now
	m.endpoints[id] = c
	m.record(ctx, func() { m.endpoints[id] = old })
	return true, nil
}

func keyOf(tenantID, key string) string { return tenantID + "\x00" + key }

func (m *MemoryStore) CreateMessage(ctx context.Context, msg *Message, deliveries []*Delivery) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if msg.IdempotencyKey != "" {
		if _, ok := m.keys[keyOf(msg.TenantID, msg.IdempotencyKey)]; ok {
			return ErrDuplicateKey
		}
		m.keys[keyOf(msg.TenantID, msg.IdempotencyKey)] = msg.ID
	}
	m.messages[msg.ID] = msg.clone()
	for _, d := range deliveries {
		m.deliveries[d.ID] = d.clone()
	}
	m.record(ctx, func() {
		delete(m.messages, msg.ID)
		if msg.IdempotencyKey != "" {
			delete(m.keys, keyOf(msg.TenantID, msg.IdempotencyKey))
		}
		for _, d := range deliveries {
			delete(m.deliveries, d.ID)
		}
	})
	return nil
}

func (m *MemoryStore) MessageByID(_ context.Context, id string) (*Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	msg, ok := m.messages[id]
	if !ok {
		return nil, ErrRecordNotFound
	}
	return msg.clone(), nil
}

func (m *MemoryStore) MessageByKey(_ context.Context, tenantID, key string) (*Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.keys[keyOf(tenantID, key)]
	if !ok {
		return nil, ErrRecordNotFound
	}
	return m.messages[id].clone(), nil
}

// newer orders messages newest first.
func newer(a, b *Message) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}

func (m *MemoryStore) Messages(_ context.Context, q MessageQuery) ([]*Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cursor := &Message{CreatedAt: q.AfterAt, ID: q.AfterID}
	sentTo := map[string]bool{}
	if q.EndpointID != "" {
		for _, d := range m.deliveries {
			if d.EndpointID == q.EndpointID {
				sentTo[d.MessageID] = true
			}
		}
	}
	var out []*Message
	for _, msg := range m.messages {
		if msg.TenantID != q.TenantID || (q.EventType != "" && msg.EventType != q.EventType) || (q.EndpointID != "" && !sentTo[msg.ID]) ||
			(!q.Since.IsZero() && msg.CreatedAt.Before(q.Since)) || (q.AfterID != "" && !newer(cursor, msg)) {
			continue
		}
		out = append(out, msg.clone())
	}
	sort.Slice(out, func(i, j int) bool { return newer(out[i], out[j]) })
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (m *MemoryStore) Deliveries(_ context.Context, messageID string) ([]*Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Delivery
	for _, d := range m.deliveries {
		if d.MessageID == messageID {
			out = append(out, d.clone())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *MemoryStore) Attempts(_ context.Context, messageID string) ([]*Attempt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Attempt
	for _, a := range m.attempts {
		if a.MessageID == messageID {
			c := *a
			out = append(out, &c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

func (m *MemoryStore) ClaimDeliveries(_ context.Context, owner string, now, leaseUntil time.Time, limit int) ([]*Delivery, error) {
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
	if len(due) > limit {
		due = due[:limit]
	}
	out := make([]*Delivery, 0, len(due))
	for _, d := range due {
		u := leaseUntil
		d.LeaseOwner, d.LeaseUntil = owner, &u
		out = append(out, d.clone())
	}
	return out, nil
}

func (m *MemoryStore) FinishDelivery(_ context.Context, id, owner string, f Finish) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deliveries[id]
	if !ok {
		return ErrLeaseLost
	}
	if d.LeaseOwner != owner || d.LeaseUntil == nil {
		return ErrLeaseLost
	}
	d.Status, d.Attempts, d.LastStatus = f.Status, f.Attempts, f.LastStatus
	if !f.NextAt.IsZero() {
		d.NextAt = f.NextAt
	}
	d.LeaseOwner, d.LeaseUntil = "", nil
	if f.Attempt != nil {
		d.UpdatedAt = f.Attempt.At
		c := *f.Attempt
		m.attempts = append(m.attempts, &c)
	}
	return nil
}

func (m *MemoryStore) Requeue(_ context.Context, q RequeueQuery, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, d := range m.deliveries {
		if d.TenantID != q.TenantID || d.Status == DeliveryPending || (q.FailedOnly && d.Status != DeliveryFailed) ||
			(q.MessageID != "" && d.MessageID != q.MessageID) || (q.EndpointID != "" && d.EndpointID != q.EndpointID) {
			continue
		}
		if !q.Since.IsZero() {
			msg := m.messages[d.MessageID]
			if msg == nil || msg.CreatedAt.Before(q.Since) {
				continue
			}
		}
		d.Status, d.Attempts, d.NextAt, d.LeaseOwner, d.LeaseUntil, d.UpdatedAt = DeliveryPending, 0, now, "", nil, now
		n++
	}
	return n, nil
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

func (m *MemoryStore) Purge(_ context.Context, before, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	gone := map[string]bool{}
	for id, msg := range m.messages {
		if msg.CreatedAt.Before(before) {
			gone[id] = true
			delete(m.messages, id)
			if msg.IdempotencyKey != "" {
				delete(m.keys, keyOf(msg.TenantID, msg.IdempotencyKey))
			}
		}
	}
	for id, d := range m.deliveries {
		if gone[d.MessageID] {
			delete(m.deliveries, id)
		}
	}
	m.attempts = slices.DeleteFunc(m.attempts, func(a *Attempt) bool { return gone[a.MessageID] })
	for k, exp := range m.seen {
		if !exp.After(now) {
			delete(m.seen, k)
		}
	}
	return len(gone), nil
}

func (m *MemoryStore) Remember(_ context.Context, key string, expires, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if exp, ok := m.seen[key]; ok && exp.After(now) {
		return false, nil
	}
	if len(m.seen) >= maxSeen {
		for k, exp := range m.seen {
			if !exp.After(now) {
				delete(m.seen, k)
			}
		}
		if len(m.seen) >= maxSeen {
			return false, errSeenFull
		}
	}
	m.seen[key] = expires
	return true, nil
}
