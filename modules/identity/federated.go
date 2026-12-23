package identity

import (
	"context"
	"crypto/subtle"
	"strings"
	"sync"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
	"github.com/valyala/fasthttp"
)

// Sign-in through providers identity does not know (identity/saml): the
// extension authenticates the person, identity keeps the round trip's
// state, links or creates the account and signs it in, as for OAuth.

// ErrSSORequired refuses a sign-in that a SignInCheck reserves for single
// sign-on (an organization enforces it on the account's e-mail domain).
var ErrSSORequired = newError(403, "SSO_REQUIRED", "sign in with your organization's single sign-on")

// SignInCheck may refuse a sign-in of a by the methods amr (AMR values)
// just before the session starts; return an *Error such as ErrSSORequired.
type SignInCheck func(ctx context.Context, a *Account, amr []string) error

type signInChecks struct {
	mu  sync.RWMutex
	fns []SignInCheck
}

// AddSignInCheck adds a check run before every session starts (password,
// e-mail, passkey, OAuth, federated, after MFA). Add checks before serving.
func (id *Identity) AddSignInCheck(fn SignInCheck) {
	id.checks.mu.Lock()
	defer id.checks.mu.Unlock()
	id.checks.fns = append(id.checks.fns, fn)
}

func (id *Identity) checkSignIn(ctx context.Context, a *Account, amr []string) error {
	id.checks.mu.RLock()
	fns := id.checks.fns
	id.checks.mu.RUnlock()
	for _, fn := range fns {
		if err := fn(ctx, a.clone(), amr); err != nil {
			return err
		}
	}
	return nil
}

// FederatedUser is a person a provider authenticated.
type FederatedUser struct {
	// Subject is the person's stable id at the provider.
	Subject string
	// Email is an address the provider vouches for: it links an account
	// with that address (verifying it) or creates one.
	Email string
	Name  string
	// SignUp creates a new account even with Config.OAuthDisableSignUp.
	SignUp bool
}

// FederatedStart is a round trip begun for provider: send State to the
// provider (SAML RelayState) and set Cookie with SetFederatedCookie.
type FederatedStart struct {
	State  string
	Cookie string
}

// StartFederated begins a round trip for an extension's provider (a name
// such as "saml:<org id>"; it is the linked identity's provider).
func (id *Identity) StartFederated(provider string, in OAuthStartInput) (*FederatedStart, error) {
	if provider == "" || len(provider) > 128 {
		return nil, invalidInput("provider is required")
	}
	st, cookie, err := id.newOAuthState(provider, in, "")
	if err != nil {
		return nil, err
	}
	return &FederatedStart{State: st.State, Cookie: cookie}, nil
}

// FinishFederated completes a round trip: the state must match the
// cookie's; then the account of u is linked or created, join runs (e.g.
// add it to an organization; an *Error fails the sign-in with its code)
// and it signs in with amr (AMRSSO, AMROAuth). It always returns where to
// send the browser, as FinishOAuth.
func (id *Identity) FinishFederated(ctx context.Context, provider, cookie, state string, u FederatedUser, amr string,
	join func(ctx context.Context, a *Account) error, m Meta) *OAuthResult {
	ctx, sp := span(ctx, "federated_callback")
	defer sp.End()
	st, err := id.readOAuthState(provider, cookie)
	if err != nil || st.Link != "" || state == "" || subtle.ConstantTimeCompare([]byte(st.State), []byte(state)) != 1 {
		return &OAuthResult{Redirect: withQuery(strings.TrimRight(id.cfg.AppURL, "/")+id.cfg.Links.OAuthError, "error", "oauth_state")}
	}
	fail := func(reason string) *OAuthResult {
		id.emit(ctx, Event{Type: EventLoginFailed, IP: m.IP, UserAgent: m.UserAgent, Email: NormalizeEmail(u.Email), Reason: provider + ":" + reason})
		return &OAuthResult{Redirect: withQuery(st.Redirect, "error", reason)}
	}
	if u.Subject == "" || NormalizeEmail(u.Email) == "" {
		return fail("oauth_failed")
	}
	if amr == "" {
		amr = AMROAuth
	}
	user := &domain.User{ID: u.Subject, Email: u.Email, EmailVerified: true, Name: u.Name}
	return id.completeSignIn(ctx, st, provider, user, u.SignUp, amr, join, m, fail)
}

// FailFederated is where to send the browser when an extension refuses
// the provider's answer before FinishFederated (reason as ?error=).
func (id *Identity) FailFederated(ctx context.Context, provider, cookie, reason string, m Meta) string {
	id.emit(ctx, Event{Type: EventLoginFailed, IP: m.IP, UserAgent: m.UserAgent, Reason: provider + ":" + reason})
	if st, err := id.readOAuthState(provider, cookie); err == nil {
		return withQuery(st.Redirect, "error", reason)
	}
	return withQuery(strings.TrimRight(id.cfg.AppURL, "/")+id.cfg.Links.OAuthError, "error", reason)
}

func (c *Config) federatedCookieName() string {
	if c.Development {
		return "nitro_fed"
	}
	return "__Host-nitro_fed"
}

// SetFederatedCookie sets (maxAge > 0) or clears (maxAge < 0) the round
// trip's cookie. It is SameSite=None outside Development: answers such as
// SAML's arrive by a cross-site POST; the sealed state still stops login
// CSRF.
func (id *Identity) SetFederatedCookie(c *nitro.Ctx, value string, maxAge int) {
	same := fasthttp.CookieSameSiteNoneMode
	if id.cfg.Development {
		same = fasthttp.CookieSameSiteLaxMode
	}
	c.SetCookieWithSameSite(id.cfg.federatedCookieName(), value, maxAge, "/", "", !id.cfg.Development, true, same)
}

// FederatedCookie reads the round trip's cookie.
func (id *Identity) FederatedCookie(c *nitro.Ctx) string {
	return strings.Clone(c.Cookie(id.cfg.federatedCookieName()))
}

// FederatedCookieMaxAge is how long a round trip may take, in seconds.
func (id *Identity) FederatedCookieMaxAge() int { return int(oauthStateTTL.Seconds()) }

// SetSessionCookie sets the session cookie of cookie-mode credentials.
func (id *Identity) SetSessionCookie(c *nitro.Ctx, cr *Credentials) {
	if cr != nil && cr.Kind == KindCookie {
		id.setCookie(c, cr.CookieValue, cr.CookieMaxAge)
	}
}

// JoinOrg adds an account to an organization with role when it is not a
// member yet (an extension's just-in-time membership, e.g. SAML).
func (id *Identity) JoinOrg(ctx context.Context, orgID, accountID, role string, m Meta) (bool, error) {
	if err := id.orgsOn(); err != nil {
		return false, err
	}
	if err := id.checkRole(role, orgID); err != nil {
		return false, err
	}
	if _, err := id.liveOrg(ctx, orgID); err != nil {
		return false, err
	}
	joined := false
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		roles, err := id.store.RolesOf(ctx, accountID, orgID)
		if err != nil || len(roles) > 0 {
			return err
		}
		if err := id.store.AssignRole(ctx, accountID, role, orgID); err != nil {
			return err
		}
		joined = true
		id.emit(ctx, Event{Type: EventRoleAssigned, AccountID: accountID, Reason: role, TenantID: orgID, IP: m.IP, UserAgent: m.UserAgent})
		return nil
	})
	id.azCache.forget(accountID)
	return joined, internal(err)
}
