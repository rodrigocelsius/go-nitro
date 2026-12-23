package audit

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

// MaxEntries is the most one read (or export) returns.
const MaxEntries = 10000

// Query narrows the log. Results are newest first.
type Query struct {
	OrgID   string
	ActorID string
	Service string
	// ActionPrefix keeps actions starting with it ("DELETE ", "auth.").
	ActionPrefix string
	Since, Until time.Time
	Limit        int
}

func (q Query) bounded() Query {
	if q.Limit <= 0 || q.Limit > MaxEntries {
		q.Limit = MaxEntries
	}
	return q
}

// Store keeps entries.
type Store interface {
	Append(ctx context.Context, entries []Entry) error
	Query(ctx context.Context, q Query) ([]Entry, error)
	// Prune deletes entries older than before.
	Prune(ctx context.Context, before time.Time) (int, error)
}

// MemoryStore is a Store in memory, for tests and single-process apps.
type MemoryStore struct {
	mu      sync.Mutex
	entries []Entry
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{} }

var _ Store = (*MemoryStore)(nil)

func (m *MemoryStore) Append(_ context.Context, entries []Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range entries {
		e.Targets = slices.Clone(e.Targets)
		m.entries = append(m.entries, e)
	}
	return nil
}

func (m *MemoryStore) Query(_ context.Context, q Query) ([]Entry, error) {
	q = q.bounded()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Entry{}
	for i := len(m.entries) - 1; i >= 0; i-- {
		e := m.entries[i]
		if q.OrgID != "" && e.OrgID != q.OrgID || q.ActorID != "" && e.ActorID != q.ActorID || q.Service != "" && e.Service != q.Service ||
			q.ActionPrefix != "" && !strings.HasPrefix(e.Action, q.ActionPrefix) ||
			!q.Since.IsZero() && e.At.Before(q.Since) || !q.Until.IsZero() && !e.At.Before(q.Until) {
			continue
		}
		e.Targets = slices.Clone(e.Targets)
		out = append(out, e)
	}
	slices.SortStableFunc(out, func(a, b Entry) int { return b.At.Compare(a.At) })
	if len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (m *MemoryStore) Prune(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.entries[:0]
	n := 0
	for _, e := range m.entries {
		if e.At.Before(before) {
			n++
			continue
		}
		kept = append(kept, e)
	}
	m.entries = kept
	return n, nil
}
