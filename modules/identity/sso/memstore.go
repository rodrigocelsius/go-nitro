package sso

import (
	"context"
	"sync"
	"time"
)

// MemoryStore is a Store in memory, for tests and single-process apps.
type MemoryStore struct {
	mu    sync.Mutex
	conns map[string]*Connection
	used  map[string]time.Time
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{conns: map[string]*Connection{}, used: map[string]time.Time{}}
}

var _ Store = (*MemoryStore)(nil)

func (m *MemoryStore) Connection(_ context.Context, orgID string) (*Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.conns[orgID]
	if !ok {
		return nil, ErrNotEnabled
	}
	return c.clone(), nil
}

func (m *MemoryStore) ConnectionByDomain(_ context.Context, domain string) (*Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.conns {
		for _, d := range c.Domains {
			if d.Name == domain && d.Verified() {
				return c.clone(), nil
			}
		}
	}
	return nil, ErrNotEnabled
}

func (m *MemoryStore) SaveConnection(_ context.Context, c *Connection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range c.Domains {
		if !d.Verified() {
			continue
		}
		for org, x := range m.conns {
			if org == c.OrgID {
				continue
			}
			for _, xd := range x.Domains {
				if xd.Name == d.Name && xd.Verified() {
					return ErrDomainTaken
				}
			}
		}
	}
	m.conns[c.OrgID] = c.clone()
	return nil
}

func (m *MemoryStore) DeleteConnection(_ context.Context, orgID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.conns, orgID)
	return nil
}

func (m *MemoryStore) UseAssertion(_ context.Context, id string, expires time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.used[id]; ok {
		return false, nil
	}
	m.used[id] = expires
	return true, nil
}

func (m *MemoryStore) PruneAssertions(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, exp := range m.used {
		if exp.Before(before) {
			delete(m.used, id)
			n++
		}
	}
	return n, nil
}
