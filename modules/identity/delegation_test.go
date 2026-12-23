package identity_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
)

var delegRoles = authz.Roles{
	"owner":  {"orgs.*", "members.*", "api_keys.*", "posts.*"},
	"admin":  {"members.manage", "posts.*"},
	"member": {"posts.read"},
	"reader": {"posts.read"},
	"writer": {"posts.read", "posts.write"},
	"root":   {"*"},
}

var delegScopes = map[string]identity.Scope{
	"read":  {Role: "reader", Requires: "posts.read"},
	"write": {Role: "writer", Requires: "posts.write"},
}

func newDelegKit(t *testing.T) *orgKit {
	t.Helper()
	ev := &events{}
	az := authz.MustNew(orgPerms, delegRoles)
	k := identitytest.New(t, identity.Config{}, identity.WithAuthorizer(az), identity.WithOrganizations("owner"),
		identity.WithScopes(delegScopes), identity.WithHooks(identity.Hooks{OnEvent: ev.hook}))
	return &orgKit{Kit: k, ev: ev}
}

func TestScopesConfigValidation(t *testing.T) {
	cfg := identity.Config{Secret: identitytest.Secret}
	if _, err := identity.New(cfg, identity.WithScopes(delegScopes)); err == nil || !strings.Contains(err.Error(), "WithAuthorizer") {
		t.Fatalf("without authorizer: %v", err)
	}
	az := authz.MustNew(orgPerms, delegRoles)
	if _, err := identity.New(cfg, identity.WithAuthorizer(az), identity.WithScopes(map[string]identity.Scope{"x": {Role: "ghost"}})); err == nil {
		t.Fatal("undefined role accepted")
	}
	if _, err := identity.New(cfg, identity.WithAuthorizer(az), identity.WithScopes(map[string]identity.Scope{"x": {Role: "reader", Requires: "nope.x"}})); err == nil {
		t.Fatal("undefined permission accepted")
	}
	if _, err := identity.New(cfg, identity.WithAuthorizer(az), identity.WithScopes(map[string]identity.Scope{"Bad Scope": {Role: "reader"}})); err == nil {
		t.Fatal("invalid scope name accepted")
	}
}

func TestNormalizeScopes(t *testing.T) {
	if got := identity.NormalizeScopes(" write read  write "); !slices.Equal(got, []string{"read", "write"}) {
		t.Fatalf("NormalizeScopes = %v", got)
	}
}

func TestIssueDelegatedSession(t *testing.T) {
	k := newDelegKit(t)
	owner := k.user(t, "ana@example.com")
	org, err := k.ID.CreateOrg(ctx, owner, "Acme", meta())
	if err != nil {
		t.Fatal(err)
	}
	owner = k.relogin(t, "ana@example.com")
	memberP := k.user(t, "bob@example.com")
	if err := k.ID.AssignRole(ctx, memberP.AccountID, "member", org.ID); err != nil {
		t.Fatal(err)
	}

	// The owner may grant both scopes; the member only read.
	if got, err := k.ID.GrantableScopes(ctx, owner.AccountID, org.ID, []string{"read", "write"}); err != nil || len(got) != 2 {
		t.Fatalf("owner grantable = %v, %v", got, err)
	}
	if got, _ := k.ID.GrantableScopes(ctx, memberP.AccountID, org.ID, []string{"read", "write"}); !slices.Equal(got, []string{"read"}) {
		t.Fatalf("member grantable = %v", got)
	}
	if _, err := k.ID.GrantableScopes(ctx, owner.AccountID, org.ID, []string{"admin"}); !errors.Is(err, identity.ErrInvalidScope) {
		t.Fatalf("unknown scope = %v", err)
	}
	if _, err := k.ID.IssueSession(ctx, memberP.AccountID, identity.SessionInput{Kind: identity.KindToken, TenantID: org.ID, ClientID: "c1", Scopes: []string{"write"}}, meta()); !errors.Is(err, identity.ErrInvalidScope) {
		t.Fatalf("member delegating write = %v", err)
	}
	if _, err := k.ID.IssueSession(ctx, owner.AccountID, identity.SessionInput{Kind: identity.KindToken, ClientID: "c1", Scopes: []string{"read"}}, meta()); err == nil {
		t.Fatal("delegation without a tenant accepted")
	}
	if _, err := k.ID.IssueSession(ctx, owner.AccountID, identity.SessionInput{Kind: "api_key"}, meta()); err == nil {
		t.Fatal("bad kind accepted")
	}

	cr, err := k.ID.IssueSession(ctx, owner.AccountID, identity.SessionInput{Kind: identity.KindToken, TenantID: org.ID, ClientID: "c1", Scopes: []string{"read", "write"}, AMR: []string{"pwd"}}, meta())
	if err != nil {
		t.Fatal(err)
	}
	p, err := k.ID.AuthenticateBearer(ctx, cr.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if p.ClientID != "c1" || !slices.Equal(p.Scopes, []string{"read", "write"}) || !slices.Equal(p.Roles, []string{"reader", "writer"}) || p.TenantID != org.ID {
		t.Fatalf("delegated principal = %+v", p)
	}
	// A delegated session never manages the organization, even for an owner.
	if _, err := k.ID.Invite(ctx, p, org.ID, identity.InviteInput{Email: "x@example.com", Role: "member"}, meta()); err == nil {
		t.Fatal("delegated session invited a member")
	}
	if _, err := k.ID.SwitchTenant(ctx, p, "", meta()); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("delegated tenant switch = %v", err)
	}

	// Refresh keeps the delegation.
	if _, err := k.ID.Refresh(ctx, cr.RefreshToken, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("plain refresh of a delegated session = %v", err)
	}
	if _, err := k.ID.RefreshClient(ctx, cr.RefreshToken, "other", meta()); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("refresh by another client = %v", err)
	}
	re, err := k.ID.RefreshClient(ctx, cr.RefreshToken, "c1", meta())
	if err != nil {
		t.Fatal(err)
	}
	if p2, err := k.ID.AuthenticateBearer(ctx, re.AccessToken); err != nil || p2.ClientID != "c1" || !slices.Equal(p2.Roles, []string{"reader", "writer"}) {
		t.Fatalf("after refresh = %+v, %v", p2, err)
	}

	// The member's read delegation loses its role once the member leaves.
	mc, err := k.ID.IssueSession(ctx, memberP.AccountID, identity.SessionInput{Kind: identity.KindToken, TenantID: org.ID, ClientID: "c2", Scopes: []string{"read"}}, meta())
	if err != nil {
		t.Fatal(err)
	}
	if mp, _ := k.ID.AuthenticateBearer(ctx, mc.AccessToken); !slices.Equal(mp.Roles, []string{"reader"}) {
		t.Fatalf("member delegated roles = %v", mp.Roles)
	}
	if err := k.ID.UnassignRole(ctx, memberP.AccountID, "member", org.ID); err != nil {
		t.Fatal(err)
	}
	k.Clock.Advance(identity.Config{}.SessionCacheTTL + 2e9)
	if mp, err := k.ID.AuthenticateBearer(ctx, mc.AccessToken); err == nil && len(mp.Roles) != 0 {
		t.Fatalf("roles after leaving = %v", mp.Roles)
	}

	// RFC 7009: another client's revocation does nothing; the owner's ends it.
	if err := k.ID.RevokeToken(ctx, re.RefreshToken, "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.AuthenticateBearer(ctx, re.AccessToken); err != nil {
		t.Fatalf("revoked by a foreign client: %v", err)
	}
	if err := k.ID.RevokeToken(ctx, "garbage", "c2"); err != nil {
		t.Fatalf("garbage token = %v", err)
	}
	if err := k.ID.RevokeToken(ctx, mc.AccessToken, "c2"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.AuthenticateBearer(ctx, mc.AccessToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("after RevokeToken(access) = %v", err)
	}

	// Revoking by id ends the session.
	if err := k.ID.RevokeSessionByID(ctx, cr.Session.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.AuthenticateBearer(ctx, cr.AccessToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("after revoke = %v", err)
	}
	if err := k.ID.RevokeSessionByID(ctx, "00000000-0000-0000-0000-000000000000", ""); err != nil {
		t.Fatalf("revoke unknown = %v", err)
	}
	if k.ev.last(identity.EventSessionIssued) == nil {
		t.Fatal("no session_issued event")
	}
}

func TestIssueSessionPlain(t *testing.T) {
	k := newDelegKit(t)
	a := register(t, k.Kit, "carla@example.com")
	cr, err := k.ID.IssueSession(ctx, a.ID, identity.SessionInput{Kind: identity.KindCookie, AMR: []string{"fed"}, Sudo: true}, meta())
	if err != nil {
		t.Fatal(err)
	}
	p, err := k.ID.AuthenticateCookie(ctx, cr.CookieValue)
	if err != nil || p.AccountID != a.ID || p.ClientID != "" {
		t.Fatalf("cookie principal = %+v, %v", p, err)
	}
	if !cr.Session.Sudo(k.Clock.Now()) {
		t.Fatal("sudo window not opened")
	}
	if _, err := k.ID.IssueSession(ctx, "00000000-0000-0000-0000-000000000000", identity.SessionInput{Kind: identity.KindToken}, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("unknown account = %v", err)
	}
	if err := k.ID.DisableAccount(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.IssueSession(ctx, a.ID, identity.SessionInput{Kind: identity.KindToken}, meta()); !errors.Is(err, identity.ErrAccountDisabled) {
		t.Fatalf("disabled account = %v", err)
	}
}
