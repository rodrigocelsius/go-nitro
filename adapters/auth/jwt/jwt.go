package jwt

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
)

// MinSecretLen is the minimum JWTSecret length accepted by New. 32 bytes
// (256 bits) matches the HS256 key size recommended by RFC 2104/NIST —
// generate with `openssl rand -hex 32`. The previous minimum of 16 was
// enough to pass validation with a short, memorable human-chosen phrase
// that has far less real entropy than its length suggests (see vuln.md
// V-25).
const MinSecretLen = 32

type Provider struct {
	secret          []byte
	issuer          string
	audience        string
	accessTokenTTL  time.Duration
	refreshTokenTTL time.Duration

	// keys is set by NewWithKeys (asymmetric signing); nil means HS256
	// with secret.
	keysMu sync.RWMutex
	keys   *keyring

	storeMu     sync.Mutex
	store       RevocationStore // revoked JTIs (guarded by its own locking)
	memoryStore bool            // store is the in-process default
}

// New creates a new JWT token provider.
// Returns an error if JWTSecret is shorter than MinSecretLen.
func New(cfg domain.AuthConfig) (*Provider, error) {
	if len(cfg.JWTSecret) < MinSecretLen {
		return nil, fmt.Errorf("jwt: JWTSecret must be at least %d characters", MinSecretLen)
	}
	p := newProvider(cfg)
	p.secret = []byte(cfg.JWTSecret)
	return p, nil
}

// newProvider applies the configuration shared by New and NewWithKeys.
func newProvider(cfg domain.AuthConfig) *Provider {
	// Documented defaults (domain.AuthConfig): a zero TTL used to mint
	// tokens that expired at issuance.
	access, refresh := cfg.AccessTokenTTL, cfg.RefreshTokenTTL
	if access <= 0 {
		access = DefaultAccessTokenTTL
	}
	if refresh <= 0 {
		refresh = DefaultRefreshTokenTTL
	}
	return &Provider{
		issuer:          cfg.Issuer,
		audience:        cfg.Audience,
		accessTokenTTL:  access,
		refreshTokenTTL: refresh,
		store:           newMemoryStore(),
		memoryStore:     true,
	}
}

// Default token lifetimes when AuthConfig leaves them zero.
const (
	DefaultAccessTokenTTL  = 15 * time.Minute
	DefaultRefreshTokenTTL = 7 * 24 * time.Hour
)

// AccessTokenTTL reports the access-token lifetime (expires_in).
func (p *Provider) AccessTokenTTL() time.Duration { return p.accessTokenTTL }

// MustNew is like New but panics on invalid config.
func MustNew(cfg domain.AuthConfig) *Provider {
	p, err := New(cfg)
	if err != nil {
		panic(err)
	}
	return p
}

// claims builds the base claim set shared by access and refresh tokens.
func (p *Provider) claims(user *domain.User, ttl time.Duration, typ string) jwt.MapClaims {
	now := time.Now()
	c := jwt.MapClaims{
		"sub":   user.ID,
		"email": user.Email,
		"roles": user.Roles,
		"iat":   now.Unix(),
		"exp":   now.Add(ttl).Unix(),
		"jti":   nitrouuid.NewString(),
		"type":  typ,
	}
	if user.TenantID != "" {
		c["tenant_id"] = user.TenantID
	}
	if p.issuer != "" {
		c["iss"] = p.issuer
	}
	if p.audience != "" {
		c["aud"] = p.audience
	}
	return c
}

// GenerateAccessToken generates an access JWT.
func (p *Provider) GenerateAccessToken(ctx context.Context, user *domain.User) (string, error) {
	return p.sign(p.claims(user, p.accessTokenTTL, "access"))
}

// GenerateRefreshToken generates a refresh JWT.
func (p *Provider) GenerateRefreshToken(ctx context.Context, user *domain.User) (string, error) {
	return p.sign(p.claims(user, p.refreshTokenTTL, "refresh"))
}

// parse validates a signed JWT: only the provider's own algorithm(s) — HS256,
// or the algorithms of the registered asymmetric keys — expiration required,
// issuer and audience checked when configured. Returns ErrUnauthorized on
// any failure.
func (p *Provider) parse(tokenStr string) (jwt.MapClaims, error) {
	methods, keyFunc := p.verification()
	opts := []jwt.ParserOption{
		jwt.WithValidMethods(methods),
		jwt.WithExpirationRequired(),
	}
	if p.issuer != "" {
		opts = append(opts, jwt.WithIssuer(p.issuer))
	}
	if p.audience != "" {
		opts = append(opts, jwt.WithAudience(p.audience))
	}
	token, err := jwt.Parse(tokenStr, keyFunc, opts...)
	if err != nil || !token.Valid {
		return nil, domain.ErrUnauthorized
	}
	mapClaims, ok := token.Claims.(jwt.MapClaims)
	if !ok {
		return nil, domain.ErrUnauthorized
	}
	return mapClaims, nil
}

// ValidateToken validates a JWT and returns the claims.
func (p *Provider) ValidateToken(ctx context.Context, tokenStr string) (*domain.Claims, error) {
	mapClaims, err := p.parse(tokenStr)
	if err != nil {
		return nil, err
	}

	if typ, _ := mapClaims["type"].(string); typ != "access" {
		return nil, domain.ErrUnauthorized
	}

	if jti, _ := mapClaims["jti"].(string); jti != "" && p.isRevoked(ctx, jti) {
		return nil, domain.ErrUnauthorized
	}

	userID, _ := mapClaims["sub"].(string)
	if userID == "" {
		return nil, domain.ErrUnauthorized
	}

	return &domain.Claims{
		UserID:   userID,
		Email:    claimString(mapClaims, "email"),
		Roles:    toStringSlice(mapClaims["roles"]),
		TenantID: domain.TenantFromClaims(func(k string) string { return claimString(mapClaims, k) }),
	}, nil
}

// RefreshToken validates a refresh token, revokes it, and returns a new token pair.
func (p *Provider) RefreshToken(ctx context.Context, refreshToken string) (*domain.TokenPair, error) {
	mapClaims, err := p.parse(refreshToken)
	if err != nil {
		return nil, err
	}

	if typ, _ := mapClaims["type"].(string); typ != "refresh" {
		return nil, domain.ErrUnauthorized
	}

	userID, _ := mapClaims["sub"].(string)
	if userID == "" {
		return nil, domain.ErrUnauthorized
	}

	// Rotate: consume the old refresh JTI. The check and the revoke are one
	// atomic step, so two concurrent refreshes with the same token cannot
	// both mint a new pair (replay of a stolen refresh token).
	if jti, _ := mapClaims["jti"].(string); jti != "" {
		exp := time.Now().Add(p.refreshTokenTTL)
		if expClaim, err := mapClaims.GetExpirationTime(); err == nil && expClaim != nil {
			exp = expClaim.Time
		}
		first, err := p.consume(ctx, jti, exp)
		if err != nil || !first {
			// Fail closed: an unreachable store must not leave the old
			// refresh token usable.
			return nil, domain.ErrUnauthorized
		}
	}

	user := &domain.User{
		ID:       userID,
		Email:    claimString(mapClaims, "email"),
		Roles:    toStringSlice(mapClaims["roles"]),
		TenantID: domain.TenantFromClaims(func(k string) string { return claimString(mapClaims, k) }),
	}

	accessToken, err := p.GenerateAccessToken(ctx, user)
	if err != nil {
		return nil, err
	}
	refreshTokenNew, err := p.GenerateRefreshToken(ctx, user)
	if err != nil {
		return nil, err
	}

	return &domain.TokenPair{
		AccessToken:  accessToken,
		RefreshToken: refreshTokenNew,
		ExpiresIn:    int(p.accessTokenTTL.Seconds()),
		TokenType:    "Bearer",
	}, nil
}

// RevokeToken blacklists the token JTI until its natural expiry.
func (p *Provider) RevokeToken(ctx context.Context, tokenStr string) error {
	mapClaims, err := p.parse(tokenStr)
	if err != nil {
		return nil // already invalid
	}
	jti, _ := mapClaims["jti"].(string)
	if jti == "" {
		return nil
	}
	exp := time.Now().Add(p.refreshTokenTTL)
	if expClaim, err := mapClaims.GetExpirationTime(); err == nil && expClaim != nil {
		exp = expClaim.Time
	}
	p.revoke(ctx, jti, exp)
	return nil
}

func (p *Provider) revoke(ctx context.Context, jti string, exp time.Time) {
	_ = p.revocationStore().Revoke(ctx, jti, exp)
}

// consume revokes jti and reports whether this call was the first to do so.
// Stores implementing RevocationConsumer do it atomically; for the others it
// falls back to check-then-revoke.
func (p *Provider) consume(ctx context.Context, jti string, exp time.Time) (bool, error) {
	store := p.revocationStore()
	if c, ok := store.(RevocationConsumer); ok {
		return c.Consume(ctx, jti, exp)
	}
	revoked, err := store.Revoked(ctx, jti)
	if err != nil || revoked {
		return false, err
	}
	return true, store.Revoke(ctx, jti, exp)
}

func (p *Provider) revocationStore() RevocationStore {
	p.storeMu.Lock()
	defer p.storeMu.Unlock()
	return p.store
}

func (p *Provider) isRevoked(ctx context.Context, jti string) bool {
	revoked, err := p.revocationStore().Revoked(ctx, jti)
	if err != nil {
		// Fail closed: an unreachable revocation store must not silently
		// accept revoked tokens.
		return true
	}
	return revoked
}

func claimString(m jwt.MapClaims, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func toStringSlice(v any) []string {
	if v == nil {
		return nil
	}
	if arr, ok := v.([]any); ok {
		result := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok {
				result = append(result, s)
			}
		}
		return result
	}
	if arr, ok := v.([]string); ok {
		return arr
	}
	return nil
}
