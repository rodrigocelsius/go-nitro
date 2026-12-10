package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Scope is something an account may delegate to an OAuth client in one
// tenant (WithScopes). A session holding scopes acts with their roles
// instead of the account's own.
type Scope struct {
	// Role the delegated session gets in the tenant. It must be defined in
	// the Authorizer.
	Role string
	// Requires is the permission the account itself must hold in the tenant
	// to grant the scope and, later, for the session to keep it: a member
	// demoted after granting loses the scope at once. Empty: any member.
	Requires string
	// Description is shown on consent screens.
	Description string
}

// WithScopes declares the scopes OAuth clients may ask for
// (identity/oauthserver). Requires WithAuthorizer.
func WithScopes(scopes map[string]Scope) Option {
	return func(i *Identity) {
		i.scopes = make(map[string]Scope, len(scopes))
		for k, v := range scopes {
			i.scopes[k] = v
		}
	}
}

// Scopes returns the declared scopes.
func (id *Identity) Scopes() map[string]Scope {
	out := make(map[string]Scope, len(id.scopes))
	for k, v := range id.scopes {
		out[k] = v
	}
	return out
}

var validScope = func(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == ':' || r == '.' || r == '-') {
			return false
		}
	}
	return true
}

func (id *Identity) validateScopes() error {
	if len(id.scopes) == 0 {
		return nil
	}
	if id.az == nil {
		return errors.New("identity: WithScopes needs WithAuthorizer")
	}
	for name, s := range id.scopes {
		if !validScope(name) {
			return fmt.Errorf("identity: invalid scope name %q", name)
		}
		if !id.az.HasRole(s.Role) {
			return fmt.Errorf("identity: scope %q: role %q is not defined", name, s.Role)
		}
		if s.Requires != "" && !id.az.Permissions().Has(s.Requires) {
			return fmt.Errorf("identity: scope %q: permission %q is not defined", name, s.Requires)
		}
	}
	return nil
}

// ErrInvalidScope: a scope that is not declared, or that the account may not
// grant in the tenant.
var ErrInvalidScope = newError(400, "INVALID_SCOPE", "unknown scope or not allowed for this account")

// ErrAccountDisabled: IssueSession for a disabled or deleted account.
var ErrAccountDisabled = newError(403, "ACCOUNT_DISABLED", "the account is disabled")

// NormalizeScopes splits a space-separated scope string (RFC 6749 §3.3),
// drops duplicates and sorts it.
func NormalizeScopes(raw string) []string {
	f := strings.Fields(raw)
	sort.Strings(f)
	return slices.Compact(f)
}

// GrantableScopes returns which of scopes the account may grant in tenantID
// (it is a member and holds each scope's Requires); ErrInvalidScope names
// an unknown scope.
func (id *Identity) GrantableScopes(ctx context.Context, accountID, tenantID string, scopes []string) ([]string, error) {
	for _, s := range scopes {
		if _, ok := id.scopes[s]; !ok {
			return nil, ErrInvalidScope
		}
	}
	roles, err := id.tenantOnlyRoles(ctx, accountID, tenantID)
	if err != nil {
		return nil, internal(err)
	}
	return id.allowedScopes(accountID, tenantID, roles, scopes), nil
}

// allowedScopes keeps the scopes the holder of roles (in tenantID) may use.
func (id *Identity) allowedScopes(accountID, tenantID string, roles, scopes []string) []string {
	if len(roles) == 0 || id.az == nil {
		return nil
	}
	subj := id.az.Subject(accountID, "", tenantID, roles, []string{AMRPassword, AMROTP})
	out := []string{}
	for _, s := range scopes {
		def, ok := id.scopes[s]
		if !ok {
			continue
		}
		if def.Requires == "" || subj.Can(def.Requires) {
			out = append(out, s)
		}
	}
	return out
}

// tenantOnlyRoles returns the roles the account holds in tenantID itself,
// without its global ones: delegation never carries a global role.
func (id *Identity) tenantOnlyRoles(ctx context.Context, accountID, tenantID string) ([]string, error) {
	rows, err := id.store.TenantRoles(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rows {
		if r.AccountID == accountID {
			out = append(out, r.Role)
		}
	}
	return out, nil
}

// delegatedRoles returns the roles of a session delegated with scopes: the
// scopes' roles, kept only while the account may still grant them.
func (id *Identity) delegatedRoles(ctx context.Context, accountID, tenantID string, scopes []string) ([]string, error) {
	if tenantID == "" {
		return nil, nil
	}
	own, err := id.tenantOnlyRoles(ctx, accountID, tenantID)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, s := range id.allowedScopes(accountID, tenantID, own, scopes) {
		if r := id.scopes[s].Role; !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out, nil
}

// SessionInput describes a session started by an extension that
// authenticated the account itself: an SSO assertion, a device
// authorization, an OAuth grant.
type SessionInput struct {
	// Kind is KindCookie (browser) or KindToken (access + refresh token).
	Kind SessionKind
	// TenantID is the active tenant ("" = the account's default).
	TenantID string
	// AMR lists how the account authenticated (RFC 8176 values).
	AMR []string
	// Remember uses the longer RememberIdle/RememberAbsolute lifetimes.
	Remember bool
	// ClientID and Scopes delegate the session to an OAuth client: it then
	// acts with the scopes' roles in TenantID (required) instead of the
	// account's. Every scope must be grantable (GrantableScopes).
	ClientID string
	Scopes   []string
	// Idle and Absolute override the lifetimes when not zero.
	Idle, Absolute time.Duration
	// Sudo opens the sudo window, as a fresh password login does.
	Sudo bool
}

// IssueSession starts a session for an account an extension authenticated
// (identity/oauthserver, identity/saml…). The account must be active.
func (id *Identity) IssueSession(ctx context.Context, accountID string, in SessionInput, m Meta) (*Credentials, error) {
	ctx, sp := span(ctx, "issue_session")
	defer sp.End()
	if in.Kind != KindCookie && in.Kind != KindToken {
		return nil, invalidInput("kind must be cookie or token")
	}
	if !validTenant(in.TenantID) {
		return nil, invalidInput("invalid tenant")
	}
	a, err := id.store.AccountByID(ctx, accountID)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, internal(err)
	}
	if !a.Active() {
		return nil, ErrAccountDisabled
	}
	if len(in.Scopes) > 0 || in.ClientID != "" {
		if in.ClientID == "" || len(in.Scopes) == 0 || in.TenantID == "" {
			return nil, invalidInput("a delegated session needs a client, scopes and a tenant")
		}
		ok, err := id.GrantableScopes(ctx, a.ID, in.TenantID, in.Scopes)
		if err != nil {
			return nil, err
		}
		if len(ok) != len(in.Scopes) {
			return nil, ErrInvalidScope
		}
	}
	now := id.now()
	s, secret := id.newSession(a, in.Kind, in.Remember, in.AMR, m, now)
	if in.TenantID != "" {
		s.TenantID = in.TenantID
	}
	s.ClientID = clip(in.ClientID, 128)
	s.Scopes = slices.Clone(in.Scopes)
	if in.Idle > 0 {
		s.IdleExpiresAt = now.Add(in.Idle)
	}
	if in.Absolute > 0 {
		s.AbsExpiresAt = now.Add(in.Absolute)
		if s.IdleExpiresAt.After(s.AbsExpiresAt) {
			s.IdleExpiresAt = s.AbsExpiresAt
		}
	}
	if in.Sudo {
		s.SudoUntil = now.Add(id.cfg.SudoTTL)
	}
	var c *Credentials
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.CreateSession(ctx, s); err != nil {
			return internal(err)
		}
		var err error
		if c, err = id.credentials(ctx, a, s, secret); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventSessionIssued, AccountID: a.ID, SessionID: s.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent, TenantID: s.TenantID, Reason: strings.TrimSpace(s.ClientID + " " + strings.Join(s.Scopes, " "))})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// RevokeSessionByID revokes one session, whoever owns it (an extension
// revoking a grant). Unknown or revoked sessions are not an error.
func (id *Identity) RevokeSessionByID(ctx context.Context, sid, reason string) error {
	if reason == "" {
		reason = RevokeUser
	}
	err := id.revoke(ctx, sid, reason)
	if errors.Is(err, ErrSessionRevoked) || errors.Is(err, ErrRecordNotFound) {
		return nil
	}
	return err
}

// RevokeToken ends the session of a refresh or access token issued to
// clientID (RFC 7009): unknown, invalid or foreign tokens are not an error,
// so the endpoint reveals nothing.
func (id *Identity) RevokeToken(ctx context.Context, token, clientID string) error {
	var sid string
	if s, secret, ok := splitSessionToken(token); ok {
		sess, err := id.store.SessionByID(ctx, s)
		if err != nil || sess.ClientID != clientID || sess.Kind != KindToken ||
			!(equalHash(sess.SecretHash, hashSecret(secret)) || equalHash(sess.PrevSecretHash, hashSecret(secret))) {
			return nil
		}
		sid = sess.ID
	} else if c, err := id.verify.Verify(token); err == nil && c.ClientID == clientID {
		sid = c.SID
	}
	if sid == "" {
		return nil
	}
	return id.RevokeSessionByID(ctx, sid, RevokeUser)
}

// Limiter returns the rate limiter, for extensions that throttle their own
// endpoints with the same backend (memory or Redis).
func (id *Identity) Limiter() Limiter { return id.limiter }

// Now is the module's clock (tests swap it).
func (id *Identity) Now() time.Time { return id.now() }

// OrganizationsEnabled reports whether WithOrganizations is on.
func (id *Identity) OrganizationsEnabled() bool { return id.orgs != nil }
