package identity

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
	"github.com/valyala/fasthttp"
)

const principalLocal = "identity.principal"

type principalCtxKey struct{}

// PrincipalFrom returns the caller set by Middleware or Optional (nil when
// the request is anonymous).
func PrincipalFrom(c *nitro.Ctx) *Principal {
	p, _ := c.Get(principalLocal).(*Principal)
	return p
}

// PrincipalFromContext is PrincipalFrom for code that only has the request
// context.Context (use cases, Resource hooks).
func PrincipalFromContext(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalCtxKey{}).(*Principal)
	return p
}

// Middleware requires a signed-in caller: a bearer access token or the
// session cookie; with WithOrganizations also an API key (Bearer nk_…),
// whose Principal has Kind KindAPIKey, no account and the key's
// permissions as its authz Subject. It fills the same request values as nitro.JWTMiddleware
// (claims, user_id, email, roles, tenant_id), so c.Claims(), c.UserID(),
// nitro.RequireRole and nitro.TenantMiddleware work unchanged.
//
//	app.SetDefaultResourceMiddleware(id.Middleware())
func (id *Identity) Middleware() nitro.Handler {
	return func(c *nitro.Ctx) error {
		p, err := id.authenticate(c)
		if err != nil {
			return err
		}
		if p == nil {
			return ErrUnauthenticated
		}
		return nil
	}
}

// Optional authenticates the caller when credentials are present and lets
// anonymous requests through. An invalid bearer token still fails (401); an
// invalid cookie is ignored.
func (id *Identity) Optional() nitro.Handler {
	return func(c *nitro.Ctx) error {
		_, err := id.authenticate(c)
		if err != nil && bearer(c) == "" {
			return nil
		}
		return err
	}
}

// RequireSudo lets the request through only inside the caller's sudo
// window (a password or passkey confirmed in the last minutes); otherwise
// 403 REAUTH_REQUIRED, and the client confirms with POST
// /auth/confirm-password. API keys never pass. Put it after Middleware on
// sensitive routes of other modules (billing refunds, credits):
//
//	billing.Sudo(id.RequireSudo())
func (id *Identity) RequireSudo() nitro.Handler {
	return func(c *nitro.Ctx) error {
		p := PrincipalFrom(c)
		if p == nil {
			return ErrUnauthenticated
		}
		if p.Kind == KindAPIKey {
			return ErrReauthRequired
		}
		_, err := id.requireSudo(c.Context(), p)
		return err
	}
}

// SessionCheck captures the request's caller and returns a check of it
// for long-lived responses (a feed stream, a download): it fails once the
// session ends (logout, revocation, password change, expiry, account
// disabled) or the API key is revoked. Call it after Middleware, while the
// request is live, and run the check as often as the response needs:
//
//	notify.StreamCheck(id.SessionCheck)
func (id *Identity) SessionCheck(c *nitro.Ctx) func(ctx context.Context) error {
	p := PrincipalFrom(c)
	if p == nil {
		return func(context.Context) error { return ErrUnauthenticated }
	}
	if p.Kind == KindAPIKey {
		secret := strings.Clone(bearer(c))
		return func(ctx context.Context) error {
			_, err := id.AuthenticateAPIKey(ctx, secret)
			return err
		}
	}
	snap := &Principal{Kind: p.Kind, AccountID: p.AccountID, SessionID: p.SessionID}
	return func(ctx context.Context) error {
		_, err := id.currentSession(ctx, snap)
		return err
	}
}

func bearer(c *nitro.Ctx) string {
	h := c.Header("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// authenticate resolves the caller (nil, nil when no credentials) and
// stores it in the request.
func (id *Identity) authenticate(c *nitro.Ctx) (*Principal, error) {
	if p := PrincipalFrom(c); p != nil {
		return p, nil
	}
	var (
		p   *Principal
		err error
	)
	ctx := c.Context()
	if tok := bearer(c); tok != "" {
		if id.orgs != nil && id.isAPIKey(tok) {
			p, err = id.AuthenticateAPIKey(ctx, tok)
		} else {
			p, err = id.AuthenticateBearer(ctx, tok)
		}
	} else if v := c.Cookie(id.cfg.cookieName()); v != "" {
		if !id.sameOrigin(c) {
			return nil, ErrCrossOrigin
		}
		p, err = id.AuthenticateCookie(ctx, v)
		if err != nil {
			id.clearCookie(c)
		}
	} else if h := c.Header("Authorization"); h != "" {
		return nil, ErrUnauthenticated
	} else {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	id.setPrincipal(c, p)
	return p, nil
}

// sessionOnly is Middleware for the account routes: API keys are refused.
func (id *Identity) sessionOnly() nitro.Handler {
	return func(c *nitro.Ctx) error {
		p, err := id.authenticate(c)
		if err != nil {
			return err
		}
		if p == nil {
			return ErrUnauthenticated
		}
		return sessionPrincipal(p)
	}
}

func (id *Identity) setPrincipal(c *nitro.Ctx, p *Principal) {
	c.Set(principalLocal, p)
	if p.Kind == KindAPIKey {
		c.Set("claims", &domain.Claims{TenantID: p.TenantID})
		c.Set("tenant_id", p.TenantID)
		c.Set("api_key_id", p.APIKeyID)
		if id.az != nil {
			authz.Attach(c, id.az)
			authz.Set(c, id.az.PermissionSubject("api_key:"+p.APIKeyID, p.TenantID, p.Permissions))
		}
		c.SetRequestContext(context.WithValue(domain.WithTenant(c.RequestContext(), p.TenantID), principalCtxKey{}, p))
		return
	}
	c.Set("claims", &domain.Claims{UserID: p.AccountID, Email: p.Email, Roles: p.Roles, TenantID: p.TenantID})
	c.Set("user_id", p.AccountID)
	c.Set("email", p.Email)
	c.Set("roles", p.Roles)
	c.Set("amr", p.AMR)
	if id.az != nil {
		authz.Attach(c, id.az)
	}
	reqCtx := c.RequestContext()
	if p.TenantID != "" {
		c.Set("tenant_id", p.TenantID)
		// Code that only gets a context.Context (stores, pgx.WithSetLocal)
		// reads it with domain.TenantFrom / nitro.TenantFrom.
		reqCtx = domain.WithTenant(reqCtx, p.TenantID)
	}
	c.SetRequestContext(context.WithValue(reqCtx, principalCtxKey{}, p))
}

// sameOrigin implements cross-origin protection for cookie-authenticated
// and cookie-setting requests, like net/http.CrossOriginProtection: safe
// methods pass; otherwise Sec-Fetch-Site must be same-origin or none, or the
// Origin must be the request's own or a TrustedOrigin. Requests with
// neither header come from non-browser clients and pass.
func (id *Identity) sameOrigin(c *nitro.Ctx) bool {
	switch c.Method() {
	case "GET", "HEAD", "OPTIONS":
		return true
	}
	origin := c.Header("Origin")
	if origin != "" && id.trustedOrigin(origin) {
		return true
	}
	switch c.Header("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "":
	default:
		return false
	}
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, c.Hostname())
}

func (id *Identity) trustedOrigin(origin string) bool {
	for _, o := range id.cfg.TrustedOrigins {
		if strings.EqualFold(strings.TrimRight(o, "/"), origin) {
			return true
		}
	}
	return false
}

// setCookie writes the session cookie: HttpOnly, SameSite=Lax, Path=/ and,
// outside development, Secure with the __Host- prefix.
func (id *Identity) setCookie(c *nitro.Ctx, value string, maxAge int) {
	c.SetCookieWithSameSite(id.cfg.cookieName(), value, maxAge, "/", "", !id.cfg.Development, true, fasthttp.CookieSameSiteLaxMode)
}

func (id *Identity) clearCookie(c *nitro.Ctx) {
	c.SetCookieWithSameSite(id.cfg.cookieName(), "", -1, "/", "", !id.cfg.Development, true, fasthttp.CookieSameSiteLaxMode)
}

// limitIP throttles the public routes per client IP.
func (id *Identity) limitIP() nitro.Handler {
	return func(c *nitro.Ctx) error {
		if id.cfg.IPRateLimit < 0 {
			return nil
		}
		ok, retry, err := id.limiter.Allow(c.Context(), "ip:"+c.ClientIP(), id.cfg.IPRateLimit, id.cfg.IPRateWindow)
		if err != nil {
			id.log.Error("identity: limiter", "err", err)
			return nil
		}
		if !ok {
			return withRetryAfter(c, tooMany(retry))
		}
		return nil
	}
}

// withRetryAfter adds the Retry-After header for a throttled error.
func withRetryAfter(c *nitro.Ctx, err error) error {
	var e *Error
	if errors.As(err, &e) && e.RetryAfter > 0 {
		c.SetHeader("Retry-After", strconv.Itoa(int((e.RetryAfter+time.Second-1)/time.Second)))
	}
	return err
}

// meta copies the request strings: fasthttp hands out views of buffers it
// reuses, and Meta outlives the request (events, audit, session records).
func meta(c *nitro.Ctx) Meta {
	return Meta{IP: strings.Clone(c.ClientIP()), UserAgent: strings.Clone(c.Header("User-Agent"))}
}

// LimitIP is the per-IP throttle of identity's public routes
// (IDENTITY_IP_RATE_LIMIT per IDENTITY_IP_RATE_WINDOW), for extensions'
// public endpoints.
func (id *Identity) LimitIP() nitro.Handler { return id.limitIP() }
