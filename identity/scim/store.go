package scim

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Store keeps provisioning configurations and the directory. Resources
// return oldest first. Not-found reads return ErrNotFound (ErrNotEnabled
// for a configuration).
type Store interface {
	Config(ctx context.Context, orgID string) (*Config, error)
	ConfigByToken(ctx context.Context, hash string) (*Config, error)
	// SaveConfig inserts or replaces the organization's configuration.
	SaveConfig(ctx context.Context, c *Config) error
	TouchConfig(ctx context.Context, orgID string, at time.Time) error
	// DeleteOrg removes the configuration and every resource.
	DeleteOrg(ctx context.Context, orgID string) error

	Resources(ctx context.Context, orgID, kind string) ([]*Resource, error)
	Resource(ctx context.Context, orgID, kind, id string) (*Resource, error)
	CountResources(ctx context.Context, orgID string) (int, error)
	// SaveResource inserts or replaces by id; another resource of the same
	// organization and kind with the same NameKey is ErrUniqueness.
	SaveResource(ctx context.Context, r *Resource) error
	DeleteResource(ctx context.Context, orgID, kind, id string) error
}

// MemoryStore is a Store in memory, for tests and single-process apps.
type MemoryStore struct {
	mu      sync.Mutex
	configs map[string]*Config
	res     map[string]*Resource // id → resource
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{configs: map[string]*Config{}, res: map[string]*Resource{}}
}

var _ Store = (*MemoryStore)(nil)

func (m *MemoryStore) Config(_ context.Context, orgID string) (*Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.configs[orgID]
	if !ok {
		return nil, ErrNotEnabled
	}
	return c.clone(), nil
}

func (m *MemoryStore) ConfigByToken(_ context.Context, hash string) (*Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.configs {
		if hash != "" && c.TokenHash == hash {
			return c.clone(), nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) SaveConfig(_ context.Context, c *Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.configs[c.OrgID] = c.clone()
	return nil
}

func (m *MemoryStore) TouchConfig(_ context.Context, orgID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.configs[orgID]; ok {
		c.LastUsedAt = &at
	}
	return nil
}

func (m *MemoryStore) DeleteOrg(_ context.Context, orgID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.configs, orgID)
	for id, r := range m.res {
		if r.OrgID == orgID {
			delete(m.res, id)
		}
	}
	return nil
}

func (m *MemoryStore) Resources(_ context.Context, orgID, kind string) ([]*Resource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Resource
	for _, r := range m.res {
		if r.OrgID == orgID && r.Kind == kind {
			out = append(out, r.clone())
		}
	}
	slices.SortFunc(out, func(a, b *Resource) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return compare(a.ID, b.ID)
	})
	return out, nil
}

func compare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (m *MemoryStore) Resource(_ context.Context, orgID, kind, id string) (*Resource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.res[id]
	if !ok || r.OrgID != orgID || r.Kind != kind {
		return nil, ErrNotFound
	}
	return r.clone(), nil
}

func (m *MemoryStore) CountResources(_ context.Context, orgID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.res {
		if r.OrgID == orgID {
			n++
		}
	}
	return n, nil
}

func (m *MemoryStore) SaveResource(_ context.Context, r *Resource) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := NameKey(r.Name)
	for id, x := range m.res {
		if id != r.ID && x.OrgID == r.OrgID && x.Kind == r.Kind && NameKey(x.Name) == key {
			return ErrUniqueness
		}
	}
	if cur, ok := m.res[r.ID]; ok && (cur.OrgID != r.OrgID || cur.Kind != r.Kind) {
		return ErrUniqueness
	}
	m.res[r.ID] = r.clone()
	return nil
}

func (m *MemoryStore) DeleteResource(_ context.Context, orgID, kind, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.res[id]
	if !ok || r.OrgID != orgID || r.Kind != kind {
		return ErrNotFound
	}
	delete(m.res, id)
	return nil
}
