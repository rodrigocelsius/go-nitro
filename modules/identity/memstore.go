package identity

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// MemoryStore is a Store kept in process memory, for development and tests.
// Its transactions roll back by undoing the writes made through the
// transaction ctx; they do not isolate concurrent transactions.
type MemoryStore struct {
	mu         sync.Mutex
	accounts   map[string]*Account
	byEmail    map[string]string // email → account id
	tokens     map[string]*Token // id → token
	sessions   map[string]*Session
	roles      map[roleKey]struct{}
	recovery   map[string][]memRecovery // account id → codes
	external   map[string]*ExternalIdentity
	passkeys   map[string]*Passkey
	challenges map[string]*Challenge // hash → challenge
	orgs       map[string]*Organization
	invites    map[string]*Invitation
	apiKeys    map[string]*APIKey
	events     []Event
}

type memRecovery struct {
	hash string
	used bool
}

type roleKey struct{ account, role, tenant string }

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		accounts:   map[string]*Account{},
		byEmail:    map[string]string{},
		tokens:     map[string]*Token{},
		sessions:   map[string]*Session{},
		roles:      map[roleKey]struct{}{},
		recovery:   map[string][]memRecovery{},
		external:   map[string]*ExternalIdentity{},
		passkeys:   map[string]*Passkey{},
		challenges: map[string]*Challenge{},
		orgs:       map[string]*Organization{},
		invites:    map[string]*Invitation{},
		apiKeys:    map[string]*APIKey{},
	}
}

var _ Store = (*MemoryStore)(nil)
var _ TenantSessionStore = (*MemoryStore)(nil)

type memTxKey struct{}

type memTx struct {
	store *MemoryStore
	undo  []func() // run under m.mu, newest first
}

func (m *MemoryStore) txOf(ctx context.Context) *memTx {
	if tx, ok := ctx.Value(memTxKey{}).(*memTx); ok && tx.store == m {
		return tx
	}
	return nil
}

// record registers an undo step when ctx is inside a transaction (m.mu held).
func (m *MemoryStore) record(ctx context.Context, fn func()) {
	if tx := m.txOf(ctx); tx != nil {
		tx.undo = append(tx.undo, fn)
	}
}

// InTx implements Store. A nested call joins the outer transaction.
func (m *MemoryStore) InTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if m.txOf(ctx) != nil {
		return fn(ctx)
	}
	outer := ctx
	ctx, scope, owner := domain.BeginTxScope(ctx)
	tx := &memTx{store: m}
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

// putAccount stores a (m.mu held) and records how to restore the old state.
func (m *MemoryStore) putAccount(ctx context.Context, a *Account) {
	prev, had := m.accounts[a.ID]
	m.accounts[a.ID] = a
	if had && prev.Email != a.Email {
		delete(m.byEmail, prev.Email)
	}
	m.byEmail[a.Email] = a.ID
	m.record(ctx, func() {
		delete(m.byEmail, a.Email)
		if had {
			m.accounts[a.ID] = prev
			m.byEmail[prev.Email] = prev.ID
		} else {
			delete(m.accounts, a.ID)
		}
	})
}

func (m *MemoryStore) putSession(ctx context.Context, s *Session) {
	prev, had := m.sessions[s.ID]
	m.sessions[s.ID] = s
	m.record(ctx, func() {
		if had {
			m.sessions[s.ID] = prev
		} else {
			delete(m.sessions, s.ID)
		}
	})
}

func (m *MemoryStore) putToken(ctx context.Context, t *Token) {
	prev, had := m.tokens[t.ID]
	m.tokens[t.ID] = t
	m.record(ctx, func() {
		if had {
			m.tokens[t.ID] = prev
		} else {
			delete(m.tokens, t.ID)
		}
	})
}

func (m *MemoryStore) CreateAccount(ctx context.Context, a *Account) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, taken := m.byEmail[a.Email]; taken {
		return ErrDuplicateEmail
	}
	m.putAccount(ctx, a.clone())
	return nil
}

func (m *MemoryStore) AccountByID(_ context.Context, id string) (*Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.accounts[id]
	if !ok {
		return nil, ErrRecordNotFound
	}
	return a.clone(), nil
}

func (m *MemoryStore) AccountByEmail(_ context.Context, email string) (*Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byEmail[email]
	if !ok {
		return nil, ErrRecordNotFound
	}
	return m.accounts[id].clone(), nil
}

func (m *MemoryStore) UpdateAccount(ctx context.Context, a *Account) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.accounts[a.ID]
	if !ok {
		return ErrRecordNotFound
	}
	if owner, taken := m.byEmail[a.Email]; taken && owner != a.ID {
		return ErrDuplicateEmail
	}
	c := a.clone()
	c.AuthzVersion, c.MFALastStep = cur.AuthzVersion, cur.MFALastStep
	m.putAccount(ctx, c)
	return nil
}

func (m *MemoryStore) AdvanceMFAStep(ctx context.Context, accountID string, step int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.accounts[accountID]
	if !ok {
		return false, ErrRecordNotFound
	}
	if step <= a.MFALastStep {
		return false, nil
	}
	c := a.clone()
	c.MFALastStep = step
	m.putAccount(ctx, c)
	return true, nil
}

// setRecovery swaps the account's codes (copy on write, undoable).
func (m *MemoryStore) setRecovery(ctx context.Context, accountID string, codes []memRecovery) {
	prev, had := m.recovery[accountID]
	if len(codes) == 0 {
		delete(m.recovery, accountID)
	} else {
		m.recovery[accountID] = codes
	}
	m.record(ctx, func() {
		if had {
			m.recovery[accountID] = prev
		} else {
			delete(m.recovery, accountID)
		}
	})
}

func (m *MemoryStore) ReplaceRecoveryCodes(ctx context.Context, accountID string, hashes []string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[accountID]; !ok {
		return ErrRecordNotFound
	}
	codes := make([]memRecovery, 0, len(hashes))
	for _, h := range hashes {
		codes = append(codes, memRecovery{hash: h})
	}
	m.setRecovery(ctx, accountID, codes)
	return nil
}

func (m *MemoryStore) UseRecoveryCode(ctx context.Context, accountID, hash string, _ time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.recovery[accountID]
	for i, c := range cur {
		if !c.used && c.hash == hash {
			next := slices.Clone(cur)
			next[i].used = true
			m.setRecovery(ctx, accountID, next)
			return true, nil
		}
	}
	return false, nil
}

func (m *MemoryStore) RecoveryCodesLeft(_ context.Context, accountID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, c := range m.recovery[accountID] {
		if !c.used {
			n++
		}
	}
	return n, nil
}

func (m *MemoryStore) DeleteAccount(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.accounts[id]
	if !ok {
		return ErrRecordNotFound
	}
	delete(m.accounts, id)
	delete(m.byEmail, a.Email)
	m.record(ctx, func() { m.accounts[id] = a; m.byEmail[a.Email] = id })
	m.setRecovery(ctx, id, nil)
	for tid, t := range m.tokens {
		if t.AccountID == id {
			delete(m.tokens, tid)
			m.record(ctx, func() { m.tokens[tid] = t })
		}
	}
	for xid, x := range m.external {
		if x.AccountID == id {
			delete(m.external, xid)
			m.record(ctx, func() { m.external[xid] = x })
		}
	}
	for pid, p := range m.passkeys {
		if p.AccountID == id {
			delete(m.passkeys, pid)
			m.record(ctx, func() { m.passkeys[pid] = p })
		}
	}
	for h, c := range m.challenges {
		if c.AccountID == id {
			delete(m.challenges, h)
			m.record(ctx, func() { m.challenges[h] = c })
		}
	}
	for sid, s := range m.sessions {
		if s.AccountID == id {
			delete(m.sessions, sid)
			m.record(ctx, func() { m.sessions[sid] = s })
		}
	}
	for k := range m.roles {
		if k.account == id {
			delete(m.roles, k)
			m.record(ctx, func() { m.roles[k] = struct{}{} })
		}
	}
	prev := m.events
	kept := make([]Event, 0, len(m.events))
	for _, e := range m.events {
		if e.AccountID != id {
			kept = append(kept, e)
		}
	}
	m.events = kept
	m.record(ctx, func() { m.events = prev })
	return nil
}

func (m *MemoryStore) CreateToken(ctx context.Context, t *Token) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, old := range m.tokens {
		if old.AccountID == t.AccountID && old.Purpose == t.Purpose && old.UsedAt == nil {
			used := old.clone()
			now := t.CreatedAt
			used.UsedAt = &now
			m.putToken(ctx, used)
		}
	}
	m.putToken(ctx, t.clone())
	return nil
}

func (m *MemoryStore) ConsumeToken(ctx context.Context, purpose TokenPurpose, hash string, now time.Time) (*Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tokens {
		if t.Purpose != purpose || t.Hash != hash {
			continue
		}
		if t.UsedAt != nil || !now.Before(t.ExpiresAt) {
			return nil, ErrRecordNotFound
		}
		used := t.clone()
		used.UsedAt = &now
		m.putToken(ctx, used)
		return used.clone(), nil
	}
	return nil, ErrRecordNotFound
}

func (m *MemoryStore) DeleteTokens(ctx context.Context, accountID string, purpose TokenPurpose) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.tokens {
		if t.AccountID == accountID && (purpose == "" || t.Purpose == purpose) {
			delete(m.tokens, id)
			m.record(ctx, func() { m.tokens[id] = t })
		}
	}
	return nil
}

func (m *MemoryStore) CreateSession(ctx context.Context, s *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := s.clone()
	c.Version = 1
	s.Version = 1
	m.putSession(ctx, c)
	return nil
}

func (m *MemoryStore) SessionByID(_ context.Context, id string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if !ok {
		return nil, ErrRecordNotFound
	}
	return s.clone(), nil
}

func (m *MemoryStore) UpdateSession(ctx context.Context, s *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.sessions[s.ID]
	if !ok {
		return ErrRecordNotFound
	}
	if cur.Version != s.Version {
		return ErrStaleSession
	}
	s.Version++
	m.putSession(ctx, s.clone())
	return nil
}

func (m *MemoryStore) ListSessions(_ context.Context, accountID string) ([]*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Session
	for _, s := range m.sessions {
		if s.AccountID == accountID && s.RevokedAt == nil {
			out = append(out, s.clone())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (m *MemoryStore) RevokeSessions(ctx context.Context, accountID, exceptID, reason string, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, s := range m.sessions {
		if s.AccountID != accountID || s.ID == exceptID || s.RevokedAt != nil {
			continue
		}
		r := s.clone()
		at := now
		r.RevokedAt, r.RevokeReason = &at, reason
		r.Version++
		m.putSession(ctx, r)
		n++
	}
	return n, nil
}

// RevokeTenantSessions implements TenantSessionStore.
func (m *MemoryStore) RevokeTenantSessions(ctx context.Context, tenantID, accountID, reason string, now time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for _, s := range m.sessions {
		if s.TenantID != tenantID || s.RevokedAt != nil || (accountID != "" && s.AccountID != accountID) {
			continue
		}
		r := s.clone()
		at := now
		r.RevokedAt, r.RevokeReason = &at, reason
		r.Version++
		m.putSession(ctx, r)
		ids = append(ids, r.ID)
	}
	sort.Strings(ids)
	return ids, nil
}

func (m *MemoryStore) RolesOf(_ context.Context, accountID, tenantID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.roles {
		if k.account == accountID && (k.tenant == "" || (tenantID != "" && k.tenant == tenantID)) {
			out = append(out, k.role)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (m *MemoryStore) TenantsOf(_ context.Context, accountID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.roles {
		if k.account == accountID && k.tenant != "" {
			out = append(out, k.tenant)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (m *MemoryStore) AssignRole(ctx context.Context, accountID, role, tenantID string) error {
	return m.changeRole(ctx, roleKey{accountID, role, tenantID}, true)
}

func (m *MemoryStore) UnassignRole(ctx context.Context, accountID, role, tenantID string) error {
	return m.changeRole(ctx, roleKey{accountID, role, tenantID}, false)
}

// changeRole adds or removes an assignment and bumps the account's
// AuthzVersion so cached permissions and tokens notice.
func (m *MemoryStore) changeRole(ctx context.Context, k roleKey, add bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.accounts[k.account]
	if !ok {
		return ErrRecordNotFound
	}
	_, has := m.roles[k]
	if has == add {
		return nil
	}
	if add {
		m.roles[k] = struct{}{}
		m.record(ctx, func() { delete(m.roles, k) })
	} else {
		delete(m.roles, k)
		m.record(ctx, func() { m.roles[k] = struct{}{} })
	}
	bumped := a.clone()
	bumped.AuthzVersion++
	m.putAccount(ctx, bumped)
	return nil
}

// memEventsMax bounds the in-memory audit trail.
const memEventsMax = 10_000

func (m *MemoryStore) RecordEvent(ctx context.Context, e Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.events) >= memEventsMax {
		m.events = append(m.events[:0], m.events[len(m.events)/2:]...)
	}
	m.events = append(m.events, e)
	m.record(ctx, func() {
		for i := len(m.events) - 1; i >= 0; i-- {
			if m.events[i] == e {
				m.events = append(m.events[:i], m.events[i+1:]...)
				return
			}
		}
	})
	return nil
}

func (m *MemoryStore) ListEvents(_ context.Context, accountID string, limit int) ([]Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Event
	for i := len(m.events) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if m.events[i].AccountID == accountID {
			out = append(out, m.events[i])
		}
	}
	return out, nil
}

func (m *MemoryStore) PruneEvents(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.events[:0]
	for _, e := range m.events {
		if !e.At.Before(before) {
			kept = append(kept, e)
		}
	}
	n := len(m.events) - len(kept)
	m.events = kept
	return n, nil
}

func (m *MemoryStore) CreateExternalIdentity(ctx context.Context, x *ExternalIdentity) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[x.AccountID]; !ok {
		return ErrRecordNotFound
	}
	for _, o := range m.external {
		if o.Provider == x.Provider && o.Subject == x.Subject {
			return ErrDuplicateIdentity
		}
	}
	c := *x
	m.external[x.ID] = &c
	m.record(ctx, func() { delete(m.external, x.ID) })
	return nil
}

func (m *MemoryStore) ExternalIdentityBySubject(_ context.Context, provider, subject string) (*ExternalIdentity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.external {
		if x.Provider == provider && x.Subject == subject {
			c := *x
			return &c, nil
		}
	}
	return nil, ErrRecordNotFound
}

func (m *MemoryStore) ExternalIdentitiesOf(_ context.Context, accountID string) ([]*ExternalIdentity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*ExternalIdentity
	for _, x := range m.external {
		if x.AccountID == accountID {
			c := *x
			out = append(out, &c)
		}
	}
	slices.SortFunc(out, func(a, b *ExternalIdentity) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *MemoryStore) DeleteExternalIdentity(ctx context.Context, accountID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	x, ok := m.external[id]
	if !ok || x.AccountID != accountID {
		return ErrRecordNotFound
	}
	delete(m.external, id)
	m.record(ctx, func() { m.external[id] = x })
	return nil
}

func (m *MemoryStore) CreatePasskey(ctx context.Context, p *Passkey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[p.AccountID]; !ok {
		return ErrRecordNotFound
	}
	for _, o := range m.passkeys {
		if o.CredentialID == p.CredentialID {
			return ErrDuplicatePasskey
		}
	}
	m.passkeys[p.ID] = p.clone()
	m.record(ctx, func() { delete(m.passkeys, p.ID) })
	return nil
}

func (m *MemoryStore) PasskeyByCredentialID(_ context.Context, credentialID string) (*Passkey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.passkeys {
		if p.CredentialID == credentialID {
			return p.clone(), nil
		}
	}
	return nil, ErrRecordNotFound
}

func (m *MemoryStore) PasskeysOf(_ context.Context, accountID string) ([]*Passkey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Passkey
	for _, p := range m.passkeys {
		if p.AccountID == accountID {
			out = append(out, p.clone())
		}
	}
	slices.SortFunc(out, func(a, b *Passkey) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *MemoryStore) UpdatePasskey(ctx context.Context, p *Passkey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.passkeys[p.ID]
	if !ok {
		return ErrRecordNotFound
	}
	c := old.clone()
	c.Name, c.Credential, c.Synced = p.Name, p.Credential, p.Synced
	if p.LastUsedAt != nil {
		t := *p.LastUsedAt
		c.LastUsedAt = &t
	} else {
		c.LastUsedAt = nil
	}
	m.passkeys[p.ID] = c
	m.record(ctx, func() { m.passkeys[p.ID] = old })
	return nil
}

func (m *MemoryStore) DeletePasskey(ctx context.Context, accountID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.passkeys[id]
	if !ok || p.AccountID != accountID {
		return ErrRecordNotFound
	}
	delete(m.passkeys, id)
	m.record(ctx, func() { m.passkeys[id] = p })
	return nil
}

func (m *MemoryStore) CreateChallenge(ctx context.Context, c *Challenge) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for h, o := range m.challenges {
		if !c.CreatedAt.Before(o.ExpiresAt) {
			delete(m.challenges, h)
		}
	}
	cp := *c
	m.challenges[c.Hash] = &cp
	m.record(ctx, func() { delete(m.challenges, c.Hash) })
	return nil
}

func (m *MemoryStore) ConsumeChallenge(ctx context.Context, hash string, now time.Time) (*Challenge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.challenges[hash]
	if !ok {
		return nil, ErrRecordNotFound
	}
	delete(m.challenges, hash)
	m.record(ctx, func() { m.challenges[hash] = c })
	if !now.Before(c.ExpiresAt) {
		return nil, ErrRecordNotFound
	}
	cp := *c
	return &cp, nil
}

func (m *MemoryStore) slugTaken(slug, except string) bool {
	if slug == "" {
		return false
	}
	for id, o := range m.orgs {
		if id != except && o.Slug == slug {
			return true
		}
	}
	return false
}

func (m *MemoryStore) CreateOrg(ctx context.Context, o *Organization) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.slugTaken(o.Slug, o.ID) {
		return ErrDuplicateSlug
	}
	m.orgs[o.ID] = o.clone()
	m.record(ctx, func() { delete(m.orgs, o.ID) })
	return nil
}

func (m *MemoryStore) OrgByID(_ context.Context, id string) (*Organization, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orgs[id]
	if !ok {
		return nil, ErrRecordNotFound
	}
	return o.clone(), nil
}

func (m *MemoryStore) OrgBySlug(_ context.Context, slug string) (*Organization, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.orgs {
		if slug != "" && o.Slug == slug {
			return o.clone(), nil
		}
	}
	return nil, ErrRecordNotFound
}

func (m *MemoryStore) UpdateOrg(ctx context.Context, o *Organization) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.orgs[o.ID]
	if !ok {
		return ErrRecordNotFound
	}
	if m.slugTaken(o.Slug, o.ID) {
		return ErrDuplicateSlug
	}
	c := old.clone()
	c.Name, c.Slug, c.UpdatedAt = o.Name, o.Slug, o.UpdatedAt
	c.DeletedAt, c.DeletedBy, c.DeletedRoles = timePtr(o.DeletedAt), o.DeletedBy, slices.Clone(o.DeletedRoles)
	m.orgs[o.ID] = c
	m.record(ctx, func() { m.orgs[o.ID] = old })
	return nil
}

func (m *MemoryStore) DeletedOrgs(_ context.Context, after, before time.Time, limit int) ([]*Organization, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Organization
	for _, o := range m.orgs {
		if o.DeletedAt != nil && !o.DeletedAt.Before(after) && o.DeletedAt.Before(before) {
			out = append(out, o.clone())
		}
	}
	slices.SortFunc(out, func(a, b *Organization) int {
		if c := a.DeletedAt.Compare(*b.DeletedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ListOrgs implements OrgLister.
func (m *MemoryStore) ListOrgs(_ context.Context, after string, limit int) ([]*Organization, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	byAge := func(a, b *Organization) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	}
	var from *Organization
	if after != "" {
		if from = m.orgs[after]; from == nil {
			return nil, nil
		}
	}
	var out []*Organization
	for _, o := range m.orgs {
		if o.DeletedAt == nil && (from == nil || byAge(o, from) > 0) {
			out = append(out, o.clone())
		}
	}
	slices.SortFunc(out, byAge)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemoryStore) PurgeOrg(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.orgs[id]
	if !ok {
		return ErrRecordNotFound
	}
	delete(m.orgs, id)
	m.record(ctx, func() { m.orgs[id] = o })
	for k := range m.roles {
		if k.tenant == id {
			delete(m.roles, k)
			m.record(ctx, func() { m.roles[k] = struct{}{} })
		}
	}
	for iid, inv := range m.invites {
		if inv.OrgID == id {
			delete(m.invites, iid)
			m.record(ctx, func() { m.invites[iid] = inv })
		}
	}
	for kid, k := range m.apiKeys {
		if k.OrgID == id {
			delete(m.apiKeys, kid)
			m.record(ctx, func() { m.apiKeys[kid] = k })
		}
	}
	return nil
}

func (m *MemoryStore) TenantRoles(_ context.Context, tenantID string) ([]RoleAssignment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []RoleAssignment
	for k := range m.roles {
		if k.tenant == tenantID {
			out = append(out, RoleAssignment{AccountID: k.account, Role: k.role, TenantID: k.tenant})
		}
	}
	slices.SortFunc(out, func(a, b RoleAssignment) int {
		if c := strings.Compare(a.AccountID, b.AccountID); c != 0 {
			return c
		}
		return strings.Compare(a.Role, b.Role)
	})
	return out, nil
}

func (m *MemoryStore) CreateInvitation(ctx context.Context, inv *Invitation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, o := range m.invites {
		if o.OrgID == inv.OrgID && o.Email == inv.Email && o.AcceptedAt == nil {
			delete(m.invites, id)
			m.record(ctx, func() { m.invites[id] = o })
		}
	}
	m.invites[inv.ID] = inv.clone()
	m.record(ctx, func() { delete(m.invites, inv.ID) })
	return nil
}

func (m *MemoryStore) InvitationByHash(_ context.Context, hash string) (*Invitation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, inv := range m.invites {
		if inv.Hash == hash {
			return inv.clone(), nil
		}
	}
	return nil, ErrRecordNotFound
}

func (m *MemoryStore) InvitationsOf(_ context.Context, orgID string) ([]*Invitation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Invitation
	for _, inv := range m.invites {
		if inv.OrgID == orgID && inv.AcceptedAt == nil {
			out = append(out, inv.clone())
		}
	}
	slices.SortFunc(out, func(a, b *Invitation) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *MemoryStore) AcceptInvitation(ctx context.Context, id string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invites[id]
	if !ok || inv.AcceptedAt != nil {
		return false, nil
	}
	c := inv.clone()
	c.AcceptedAt = &now
	m.invites[id] = c
	m.record(ctx, func() { m.invites[id] = inv })
	return true, nil
}

func (m *MemoryStore) DeleteInvitation(ctx context.Context, orgID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invites[id]
	if !ok || inv.OrgID != orgID || inv.AcceptedAt != nil {
		return ErrRecordNotFound
	}
	delete(m.invites, id)
	m.record(ctx, func() { m.invites[id] = inv })
	return nil
}

func (m *MemoryStore) CreateAPIKey(ctx context.Context, k *APIKey) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.apiKeys[k.ID] = k.clone()
	m.record(ctx, func() { delete(m.apiKeys, k.ID) })
	return nil
}

func (m *MemoryStore) APIKeyByHash(_ context.Context, hash string) (*APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.apiKeys {
		if k.Hash == hash {
			return k.clone(), nil
		}
	}
	return nil, ErrRecordNotFound
}

func (m *MemoryStore) APIKeysOf(_ context.Context, orgID string) ([]*APIKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*APIKey
	for _, k := range m.apiKeys {
		if k.OrgID == orgID && k.RevokedAt == nil {
			out = append(out, k.clone())
		}
	}
	slices.SortFunc(out, func(a, b *APIKey) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *MemoryStore) RevokeAPIKey(ctx context.Context, orgID, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.apiKeys[id]
	if !ok || k.OrgID != orgID || k.RevokedAt != nil {
		return ErrRecordNotFound
	}
	c := k.clone()
	c.RevokedAt = &now
	m.apiKeys[id] = c
	m.record(ctx, func() { m.apiKeys[id] = k })
	return nil
}

func (m *MemoryStore) TouchAPIKey(ctx context.Context, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.apiKeys[id]
	if !ok {
		return ErrRecordNotFound
	}
	c := k.clone()
	c.LastUsedAt = &now
	m.apiKeys[id] = c
	m.record(ctx, func() { m.apiKeys[id] = k })
	return nil
}
