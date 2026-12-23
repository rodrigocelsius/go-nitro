package identity

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
)

// APIKeyInput describes a new API key.
type APIKeyInput struct {
	Name string
	// Permissions the key holds: declared permissions ("posts.read") or
	// resource wildcards ("posts.*") the caller holds too; not "*".
	Permissions []string
	// ExpiresAt, when set, must be in the future.
	ExpiresAt *time.Time
}

// NewAPIKey is a created key and its secret, shown once.
type NewAPIKey struct {
	*APIKey
	Secret string `json:"secret"`
}

// CreateAPIKey mints an API key for the organization (api_keys.manage and
// sudo). The caller must hold every permission given to the key.
func (id *Identity) CreateAPIKey(ctx context.Context, p *Principal, orgID string, in APIKeyInput, m Meta) (*NewAPIKey, error) {
	ctx, sp := span(ctx, "create_api_key")
	defer sp.End()
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return nil, err
	}
	if err := sc.require(PermAPIKeysManage); err != nil {
		return nil, err
	}
	if _, err := id.requireSudo(ctx, p); err != nil {
		return nil, err
	}
	name, ok := normalizeName(in.Name)
	if !ok || name == "" {
		return nil, invalidInput("name is required, up to 100 characters")
	}
	perms := slices.Compact(slices.Sorted(slices.Values(in.Permissions)))
	if len(perms) == 0 || len(perms) > 100 {
		return nil, invalidInput("permissions: give between 1 and 100")
	}
	for _, perm := range perms {
		if perm == authz.Wildcard || !id.az.Permissions().Has(perm) {
			return nil, invalidInput("unknown permission " + perm)
		}
		if !sc.subject.Can(perm) {
			return nil, ErrForbidden
		}
	}
	now := id.now()
	if in.ExpiresAt != nil && !in.ExpiresAt.After(now) {
		return nil, invalidInput("expires_at must be in the future")
	}
	keys, err := id.store.APIKeysOf(ctx, orgID)
	if err != nil {
		return nil, internal(err)
	}
	if len(keys) >= MaxAPIKeys {
		return nil, ErrAPIKeyLimit
	}
	secret := id.cfg.APIKeyPrefix + randomToken()
	k := &APIKey{
		ID: newID(), OrgID: orgID, Name: name, Hash: hashSecret(secret), Hint: secret[len(secret)-4:],
		Permissions: perms, CreatedBy: sc.account.ID, ExpiresAt: timePtr(in.ExpiresAt), CreatedAt: now,
	}
	if k.ExpiresAt != nil {
		u := k.ExpiresAt.UTC()
		k.ExpiresAt = &u
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.CreateAPIKey(ctx, k); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventAPIKeyCreated, AccountID: sc.account.ID, SessionID: p.SessionID, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: k.ID})
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return &NewAPIKey{APIKey: k, Secret: secret}, nil
}

// APIKeys lists the organization's keys that are not revoked (api_keys.manage).
func (id *Identity) APIKeys(ctx context.Context, p *Principal, orgID string) ([]*APIKey, error) {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return nil, err
	}
	if err := sc.require(PermAPIKeysManage); err != nil {
		return nil, err
	}
	keys, err := id.store.APIKeysOf(ctx, orgID)
	if err != nil {
		return nil, internal(err)
	}
	if keys == nil {
		keys = []*APIKey{}
	}
	return keys, nil
}

// RevokeAPIKey revokes one of the organization's keys (api_keys.manage).
// Other replicas stop accepting it within Config.SessionCacheTTL.
func (id *Identity) RevokeAPIKey(ctx context.Context, p *Principal, orgID, keyID string, m Meta) error {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return err
	}
	if err := sc.require(PermAPIKeysManage); err != nil {
		return err
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		err := id.store.RevokeAPIKey(ctx, orgID, keyID, id.now())
		if errors.Is(err, ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventAPIKeyRevoked, AccountID: sc.account.ID, SessionID: p.SessionID, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: keyID})
		return nil
	})
	id.keyCache.clear()
	return internal(err)
}

// validAPIKeyPrefix reports whether p may start API keys ("nk_", "ak_").
func validAPIKeyPrefix(p string) bool {
	if len(p) < 2 || len(p) > 8 || p[len(p)-1] != '_' || p[0] < 'a' || p[0] > 'z' {
		return false
	}
	for i := 1; i < len(p)-1; i++ {
		if c := p[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// isAPIKey reports whether a bearer token is meant as an API key (not a
// session token): it starts with the prefix or has the legacy shape.
func (id *Identity) isAPIKey(tok string) bool {
	return strings.HasPrefix(tok, id.cfg.APIKeyPrefix) || id.cfg.LegacyAPIKey != nil && id.cfg.LegacyAPIKey(tok)
}

// validAPIKeyShape reports whether s can be an API key of this instance.
func (id *Identity) validAPIKeyShape(s string) bool {
	if rest, ok := strings.CutPrefix(s, id.cfg.APIKeyPrefix); ok && validTokenShape(rest) {
		return true
	}
	return id.cfg.LegacyAPIKey != nil && len(s) <= 256 && id.cfg.LegacyAPIKey(s)
}

// AuthenticateAPIKey resolves an API key (Bearer nk_…, or Config.APIKeyPrefix) to a Principal of
// kind KindAPIKey. Lookups are cached for Config.SessionCacheTTL.
func (id *Identity) AuthenticateAPIKey(ctx context.Context, secret string) (*Principal, error) {
	if id.orgs == nil || !id.validAPIKeyShape(secret) {
		return nil, ErrUnauthenticated
	}
	now := id.now()
	h := hashSecret(secret)
	k, ok := id.keyCache.get(h, now)
	if !ok {
		var err error
		k, err = id.store.APIKeyByHash(ctx, h)
		if errors.Is(err, ErrRecordNotFound) {
			return nil, ErrUnauthenticated
		}
		if err != nil {
			return nil, internal(err)
		}
		o, err := id.store.OrgByID(ctx, k.OrgID)
		if errors.Is(err, ErrRecordNotFound) {
			return nil, ErrUnauthenticated
		}
		if err != nil {
			return nil, internal(err)
		}
		if o.DeletedAt != nil {
			return nil, ErrUnauthenticated
		}
		id.keyCache.put(h, k, now)
	}
	if !k.Active(now) {
		return nil, ErrUnauthenticated
	}
	if id.keyCache.touch(h, k, now) {
		if err := id.store.TouchAPIKey(ctx, k.ID, now); err != nil {
			id.log.Error("identity: touch api key", "err", err)
		}
	}
	return &Principal{Kind: KindAPIKey, APIKeyID: k.ID, TenantID: k.OrgID, Permissions: slices.Clone(k.Permissions)}, nil
}

// apiKeyCache remembers API key lookups for a short TTL. Cached keys are
// shared between requests and never modified.
type apiKeyCache struct {
	mu  sync.Mutex
	ttl time.Duration
	m   map[string]cachedKey
}

type cachedKey struct {
	k       *APIKey
	fetched time.Time
	touched time.Time // last LastUsedAt written by this replica
}

const apiKeyCacheMax = 10_000

func newAPIKeyCache(ttl time.Duration) *apiKeyCache {
	return &apiKeyCache{ttl: ttl, m: map[string]cachedKey{}}
}

// forgetOrg drops the cached keys of an organization.
func (c *apiKeyCache) forgetOrg(orgID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for h, e := range c.m {
		if e.k.OrgID == orgID {
			delete(c.m, h)
		}
	}
}

func (c *apiKeyCache) get(hash string, now time.Time) (*APIKey, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[hash]
	if !ok || now.Sub(e.fetched) >= c.ttl {
		return nil, false
	}
	return e.k, true
}

func (c *apiKeyCache) put(hash string, k *APIKey, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= apiKeyCacheMax {
		clear(c.m)
	}
	c.m[hash] = cachedKey{k: k, fetched: now}
}

// touch reports whether k's last_used_at is due (once per
// apiKeyTouchEvery), recording now when it is.
func (c *apiKeyCache) touch(hash string, k *APIKey, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	last := c.m[hash].touched
	if last.IsZero() && k.LastUsedAt != nil {
		last = *k.LastUsedAt
	}
	if !last.IsZero() && now.Sub(last) < apiKeyTouchEvery {
		return false
	}
	if e, ok := c.m[hash]; ok {
		e.touched = now
		c.m[hash] = e
	}
	return true
}

func (c *apiKeyCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.m)
}
