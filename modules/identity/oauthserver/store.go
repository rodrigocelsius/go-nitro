package oauthserver

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// ErrNotFound is returned by stores for a missing or expired record.
var ErrNotFound = errors.New("oauthserver: not found")

// Store persists clients, authorization codes and device authorizations.
// Grants are identity sessions, so they are not stored here.
// NewMemoryStore serves tests; identity/sqlstore (Store.OAuth) serves
// production. Implementations must be safe for concurrent use.
type Store interface {
	CreateClient(ctx context.Context, c *Client) error
	// ClientByID returns ErrNotFound for an unknown client.
	ClientByID(ctx context.Context, id string) (*Client, error)
	// CountClientsSince counts the clients registered at or after t.
	CountClientsSince(ctx context.Context, t time.Time) (int, error)

	CreateCode(ctx context.Context, c *Code) error
	// ConsumeCode atomically deletes the code with this hash and returns
	// it; ErrNotFound when none (one caller wins).
	ConsumeCode(ctx context.Context, hash string) (*Code, error)

	CreateDevice(ctx context.Context, d *DeviceAuth) error
	// DeviceByHash finds a device authorization by its device code hash.
	DeviceByHash(ctx context.Context, hash string) (*DeviceAuth, error)
	// DeviceByUserCode finds the pending, unexpired authorization of a user
	// code at now.
	DeviceByUserCode(ctx context.Context, userCode string, now time.Time) (*DeviceAuth, error)
	// UpdateDevice writes Status, AccountID, TenantID, Scopes and AMR when
	// the stored status is from, reporting whether it did.
	UpdateDevice(ctx context.Context, d *DeviceAuth, from string) (bool, error)
	// TouchDevice records a poll at now.
	TouchDevice(ctx context.Context, id string, now time.Time) error

	// DeleteExpired removes codes and device authorizations that expired
	// before t and returns how many.
	DeleteExpired(ctx context.Context, before time.Time) (int, error)
}

// MemoryStore is a Store in process memory, for development and tests.
type MemoryStore struct {
	mu      sync.Mutex
	clients map[string]*Client
	codes   map[string]*Code // hash → code
	devices map[string]*DeviceAuth
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{clients: map[string]*Client{}, codes: map[string]*Code{}, devices: map[string]*DeviceAuth{}}
}

var _ Store = (*MemoryStore)(nil)

func (m *MemoryStore) CreateClient(_ context.Context, c *Client) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clients[c.ID] = c.clone()
	return nil
}

func (m *MemoryStore) ClientByID(_ context.Context, id string) (*Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.clients[id]
	if !ok {
		return nil, ErrNotFound
	}
	return c.clone(), nil
}

func (m *MemoryStore) CountClientsSince(_ context.Context, t time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, c := range m.clients {
		if !c.CreatedAt.Before(t) {
			n++
		}
	}
	return n, nil
}

func (m *MemoryStore) CreateCode(_ context.Context, c *Code) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes[c.Hash] = c.clone()
	return nil
}

func (m *MemoryStore) ConsumeCode(_ context.Context, hash string) (*Code, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.codes[hash]
	if !ok {
		return nil, ErrNotFound
	}
	delete(m.codes, hash)
	return c, nil
}

func (m *MemoryStore) CreateDevice(_ context.Context, d *DeviceAuth) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.devices[d.ID] = d.clone()
	return nil
}

func (m *MemoryStore) DeviceByHash(_ context.Context, hash string) (*DeviceAuth, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.devices {
		if d.Hash == hash {
			return d.clone(), nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) DeviceByUserCode(_ context.Context, userCode string, now time.Time) (*DeviceAuth, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.devices {
		if d.UserCode == userCode && d.Status == DevicePending && now.Before(d.ExpiresAt) {
			return d.clone(), nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) UpdateDevice(_ context.Context, d *DeviceAuth, from string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.devices[d.ID]
	if !ok || old.Status != from {
		return false, nil
	}
	c := old.clone()
	c.Status, c.AccountID, c.TenantID = d.Status, d.AccountID, d.TenantID
	c.Scopes, c.AMR = slices.Clone(d.Scopes), slices.Clone(d.AMR)
	m.devices[d.ID] = c
	return true, nil
}

func (m *MemoryStore) TouchDevice(_ context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d, ok := m.devices[id]; ok {
		c := d.clone()
		c.LastPollAt = &now
		m.devices[id] = c
	}
	return nil
}

func (m *MemoryStore) DeleteExpired(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for h, c := range m.codes {
		if c.ExpiresAt.Before(before) {
			delete(m.codes, h)
			n++
		}
	}
	for id, d := range m.devices {
		if d.ExpiresAt.Before(before) {
			delete(m.devices, id)
			n++
		}
	}
	return n, nil
}
