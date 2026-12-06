package identity

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Credentials are what a client receives when a session starts or renews.
type Credentials struct {
	Kind    SessionKind
	Account *Account
	Session *Session
	// CookieValue is the session cookie (KindCookie). CookieMaxAge is its
	// Max-Age in seconds; 0 means a browser-session cookie.
	CookieValue  string
	CookieMaxAge int
	// AccessToken / RefreshToken / ExpiresIn (seconds) are set for KindToken.
	AccessToken  string
	RefreshToken string
	ExpiresIn    int
}

// Principal is the authenticated caller of a request.
type Principal struct {
	AccountID    string
	Email        string
	Roles        []string
	TenantID     string
	SessionID    string
	Kind         SessionKind
	AMR          []string
	AuthzVersion int64
}

// newSession builds (does not store) a session for a at now.
func (id *Identity) newSession(a *Account, kind SessionKind, remember bool, amr []string, m Meta, now time.Time) (*Session, string) {
	idle, abs := id.cfg.SessionIdle, id.cfg.SessionAbsolute
	if remember {
		idle, abs = id.cfg.RememberIdle, id.cfg.RememberAbsolute
	}
	secret := randomToken()
	s := &Session{
		ID:            newID(),
		AccountID:     a.ID,
		Kind:          kind,
		SecretHash:    hashSecret(secret),
		AMR:           slices.Clone(amr),
		TenantID:      a.TenantID,
		UserAgent:     clip(m.UserAgent, 512),
		IP:            clip(m.IP, 64),
		Remember:      remember,
		CreatedAt:     now,
		LastUsedAt:    now,
		AbsExpiresAt:  now.Add(abs),
		IdleExpiresAt: now.Add(idle),
	}
	return s, secret
}

// startSession stores a new session for a and returns its credentials. A
// fresh authentication opens the sudo window.
func (id *Identity) startSession(ctx context.Context, a *Account, kind SessionKind, remember bool, amr []string, m Meta) (*Credentials, error) {
	now := id.now()
	s, secret := id.newSession(a, kind, remember, amr, m, now)
	s.SudoUntil = now.Add(id.cfg.SudoTTL)
	if err := id.store.CreateSession(ctx, s); err != nil {
		return nil, internal(err)
	}
	return id.credentials(ctx, a, s, secret)
}

// credentials packs the client-side secrets of s.
func (id *Identity) credentials(ctx context.Context, a *Account, s *Session, secret string) (*Credentials, error) {
	c := &Credentials{Kind: s.Kind, Account: a, Session: s}
	if s.Kind == KindCookie {
		c.CookieValue = sessionToken(s.ID, secret)
		if s.Remember {
			c.CookieMaxAge = int(s.AbsExpiresAt.Sub(id.now()).Seconds())
		}
		return c, nil
	}
	roles, err := id.store.RolesOf(ctx, a.ID, s.TenantID)
	if err != nil {
		return nil, internal(err)
	}
	access, err := id.issueAccess(a, s, roles)
	if err != nil {
		return nil, internal(err)
	}
	c.AccessToken = access
	c.RefreshToken = sessionToken(s.ID, secret)
	c.ExpiresIn = int(id.cfg.AccessTTL.Seconds())
	return c, nil
}

func (id *Identity) issueAccess(a *Account, s *Session, roles []string) (string, error) {
	now := id.now()
	return id.signer.sign(&AccessClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   a.ID,
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(id.cfg.AccessTTL)),
			ID:        randomToken()[:22],
		},
		SID:   s.ID,
		AMR:   s.AMR,
		TID:   s.TenantID,
		AZV:   a.AuthzVersion,
		Email: a.Email,
		Roles: roles,
	})
}

// liveSession loads sid and checks it can authenticate.
func (id *Identity) liveSession(ctx context.Context, sid string) (*Session, error) {
	s, err := id.store.SessionByID(ctx, sid)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrSessionRevoked
	}
	if err != nil {
		return nil, internal(err)
	}
	if !s.Active(id.now()) {
		return nil, ErrSessionRevoked
	}
	return s, nil
}

// touchEvery bounds how often a request slides the idle timeout (a write).
const touchEvery = time.Minute

// touch slides the idle timeout of s, at most once per touchEvery.
func (id *Identity) touch(ctx context.Context, s *Session) {
	now := id.now()
	if now.Sub(s.LastUsedAt) < touchEvery {
		return
	}
	idle := id.cfg.SessionIdle
	if s.Remember {
		idle = id.cfg.RememberIdle
	}
	s.LastUsedAt = now
	s.IdleExpiresAt = now.Add(idle)
	if s.IdleExpiresAt.After(s.AbsExpiresAt) {
		s.IdleExpiresAt = s.AbsExpiresAt
	}
	// A concurrent request touched it first: that is just as good.
	_ = id.store.UpdateSession(ctx, s)
}

// AuthenticateCookie resolves a session cookie value.
func (id *Identity) AuthenticateCookie(ctx context.Context, value string) (*Principal, error) {
	sid, secret, ok := splitSessionToken(value)
	if !ok {
		return nil, ErrUnauthenticated
	}
	s, err := id.liveSession(ctx, sid)
	if err != nil {
		return nil, err
	}
	if s.Kind != KindCookie || !equalHash(s.SecretHash, hashSecret(secret)) {
		return nil, ErrUnauthenticated
	}
	a, err := id.store.AccountByID(ctx, s.AccountID)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrSessionRevoked
	}
	if err != nil {
		return nil, internal(err)
	}
	if !a.Active() || s.CreatedAt.Before(a.SessionsSince) {
		return nil, ErrSessionRevoked
	}
	roles, err := id.store.RolesOf(ctx, a.ID, s.TenantID)
	if err != nil {
		return nil, internal(err)
	}
	id.touch(ctx, s)
	return &Principal{
		AccountID: a.ID, Email: a.Email, Roles: roles, TenantID: s.TenantID,
		SessionID: s.ID, Kind: KindCookie, AMR: s.AMR, AuthzVersion: a.AuthzVersion,
	}, nil
}

// AuthenticateBearer validates an access token and, unless
// DisableSessionCheck, that its session is still alive (cached briefly).
func (id *Identity) AuthenticateBearer(ctx context.Context, token string) (*Principal, error) {
	c, err := id.verify.Verify(token)
	if err != nil {
		return nil, ErrUnauthenticated
	}
	if !id.cfg.DisableSessionCheck {
		now := id.now()
		s, ok := id.cache.get(c.SID, now)
		if !ok {
			s, err = id.store.SessionByID(ctx, c.SID)
			if errors.Is(err, ErrRecordNotFound) {
				return nil, ErrSessionRevoked
			}
			if err != nil {
				return nil, internal(err)
			}
			id.cache.put(s, now)
		}
		if !s.Active(now) || s.AccountID != c.Subject {
			return nil, ErrSessionRevoked
		}
	}
	return &Principal{
		AccountID: c.Subject, Email: c.Email, Roles: c.Roles, TenantID: c.TID,
		SessionID: c.SID, Kind: KindToken, AMR: c.AMR, AuthzVersion: c.AZV,
	}, nil
}

// sessionCache remembers bearer session lookups for a short TTL.
type sessionCache struct {
	mu   sync.Mutex
	ttl  time.Duration
	m    map[string]cachedSession
	next time.Time
}

type cachedSession struct {
	s       *Session
	fetched time.Time
}

const sessionCacheMax = 50_000

func newSessionCache(ttl time.Duration) *sessionCache {
	return &sessionCache{ttl: ttl, m: map[string]cachedSession{}}
}

func (c *sessionCache) get(sid string, now time.Time) (*Session, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[sid]
	if !ok || now.Sub(e.fetched) >= c.ttl || now.Before(e.fetched) {
		return nil, false
	}
	return e.s, true
}

func (c *sessionCache) put(s *Session, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.After(c.next) || len(c.m) >= sessionCacheMax {
		for k, e := range c.m {
			if now.Sub(e.fetched) >= c.ttl {
				delete(c.m, k)
			}
		}
		if len(c.m) >= sessionCacheMax {
			clear(c.m)
		}
		c.next = now.Add(c.ttl)
	}
	c.m[s.ID] = cachedSession{s: s.clone(), fetched: now}
}

// forget drops sids revoked by this process, so logout is immediate here.
func (c *sessionCache) forget(sids ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, sid := range sids {
		delete(c.m, sid)
	}
}

// forgetAccount drops every cached session of the account.
func (c *sessionCache) forgetAccount(accountID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.m {
		if e.s.AccountID == accountID {
			delete(c.m, k)
		}
	}
}
