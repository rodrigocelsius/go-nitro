package identity_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
	"golang.org/x/crypto/bcrypt"
)

var orgPerms = authz.Define(append(identity.OrgResources(), authz.Resource("posts", "read", "write"))...)

var orgRoles = authz.Roles{
	"owner":  {"orgs.*", "members.*", "api_keys.*", "posts.*"},
	"admin":  {"members.manage", "posts.*"},
	"member": {"posts.read"},
}

type orgKit struct {
	*identitytest.Kit
	ev *events
}

func newOrgKit(t *testing.T, cfg identity.Config) *orgKit {
	t.Helper()
	ev := &events{}
	az := authz.MustNew(orgPerms, orgRoles, authz.BypassRoles("root"))
	k := identitytest.New(t, cfg, identity.WithAuthorizer(az), identity.WithOrganizations("owner"),
		identity.WithHooks(identity.Hooks{OnEvent: ev.hook}))
	return &orgKit{Kit: k, ev: ev}
}

// user registers, verifies and signs in addr.
func (k *orgKit) user(t *testing.T, addr string) *identity.Principal {
	t.Helper()
	register(t, k.Kit, addr)
	return principal(t, k.Kit, login(t, k.Kit, addr, identity.KindToken))
}

// relogin starts a fresh session (sudo, current roles).
func (k *orgKit) relogin(t *testing.T, addr string) *identity.Principal {
	t.Helper()
	return principal(t, k.Kit, login(t, k.Kit, addr, identity.KindToken))
}

func (k *orgKit) inviteToken(t *testing.T, p *identity.Principal, org, addr, role string) string {
	t.Helper()
	if _, err := k.ID.Invite(ctx, p, org, identity.InviteInput{Email: addr, Role: role}, meta()); err != nil {
		t.Fatalf("Invite %s: %v", addr, err)
	}
	k.ID.Flush()
	return k.Mailer.Token(addr, identity.MailInvitation)
}

func TestOrgsConfigValidation(t *testing.T) {
	cfg := identity.Config{Secret: identitytest.Secret}
	if _, err := identity.New(cfg, identity.WithOrganizations("owner")); err == nil || !strings.Contains(err.Error(), "WithAuthorizer") {
		t.Fatalf("without authorizer: %v", err)
	}
	noPerms := authz.MustNew(authz.Define(authz.Resource("posts", "read")), authz.Roles{"owner": {"*"}})
	if _, err := identity.New(cfg, identity.WithAuthorizer(noPerms), identity.WithOrganizations("owner")); err == nil || !strings.Contains(err.Error(), "orgs.manage") {
		t.Fatalf("without permissions: %v", err)
	}
	az := authz.MustNew(orgPerms, orgRoles)
	if _, err := identity.New(cfg, identity.WithAuthorizer(az), identity.WithOrganizations("boss")); err == nil {
		t.Fatal("undefined owner role")
	}
	if _, err := identity.New(cfg, identity.WithAuthorizer(az), identity.WithOrganizations("admin")); err == nil {
		t.Fatal("owner role without the permissions")
	}
	k := identitytest.New(t, identity.Config{})
	p := principal(t, k, login(t, k, register(t, k, "ana@example.com").Email, identity.KindToken))
	if _, err := k.ID.CreateOrg(ctx, p, "Acme", meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("orgs off: %v", err)
	}
}

func TestOrgLifecycle(t *testing.T) {
	k := newOrgKit(t, identity.Config{})
	ana := k.user(t, "ana@example.com")
	o, err := k.ID.CreateOrg(ctx, ana, "  Acme  ", meta())
	if err != nil || o.Name != "Acme" || o.ID == "" {
		t.Fatalf("CreateOrg = %+v, %v", o, err)
	}
	if _, err := k.ID.CreateOrg(ctx, ana, " ", meta()); !errors.Is(err, identity.ErrInvalidInput) {
		t.Fatalf("empty name: %v", err)
	}
	if ev := k.ev.last(identity.EventOrgCreated); ev == nil || ev.TenantID != o.ID {
		t.Fatalf("event: %+v", ev)
	}
	list, err := k.ID.Orgs(ctx, ana)
	if err != nil || len(list) != 1 || list[0].ID != o.ID {
		t.Fatalf("Orgs = %+v, %v", list, err)
	}
	if roles, _ := k.ID.RolesOf(ctx, ana.AccountID, o.ID); !slices.Equal(roles, []string{"owner"}) {
		t.Fatalf("creator roles: %v", roles)
	}
	if o, err = k.ID.RenameOrg(ctx, ana, o.ID, "Acme Inc", meta()); err != nil || o.Name != "Acme Inc" {
		t.Fatalf("RenameOrg = %+v, %v", o, err)
	}

	// Invite Bia, who signs up on her own and accepts.
	tok := k.inviteToken(t, ana, o.ID, "Bia@Example.com", "member")
	k.ID.Flush()
	m := k.Mailer.To("bia@example.com", identity.MailInvitation)
	if len(m) != 1 || !strings.Contains(m[0].Text, "Acme Inc") || !strings.HasPrefix(m[0].Link, "https://app.test/invitations/accept?token=") {
		t.Fatalf("invitation mail: %+v", m)
	}
	info, err := k.ID.Invitation(ctx, tok)
	if err != nil || info.Org != "Acme Inc" || info.Email != "bia@example.com" || info.Role != "member" {
		t.Fatalf("Invitation = %+v, %v", info, err)
	}
	bia := k.user(t, "bia@example.com")
	if _, err := k.ID.Org(ctx, bia, o.ID); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("non-member sees the org: %v", err)
	}
	cid := k.user(t, "cid@example.com")
	if _, err := k.ID.AcceptInvitation(ctx, cid, tok, meta()); !errors.Is(err, identity.ErrInvitationEmail) {
		t.Fatalf("accepted by another address: %v", err)
	}
	if got, err := k.ID.AcceptInvitation(ctx, bia, tok, meta()); err != nil || got.ID != o.ID {
		t.Fatalf("AcceptInvitation = %+v, %v", got, err)
	}
	if _, err := k.ID.AcceptInvitation(ctx, bia, tok, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("accepted twice: %v", err)
	}
	members, err := k.ID.Members(ctx, bia, o.ID)
	if err != nil || len(members) != 2 {
		t.Fatalf("Members = %+v, %v", members, err)
	}
	if _, err := k.ID.Invite(ctx, bia, o.ID, identity.InviteInput{Email: "dan@example.com", Role: "member"}, meta()); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("member invites: %v", err)
	}
	if _, err := k.ID.Invite(ctx, ana, o.ID, identity.InviteInput{Email: "bia@example.com", Role: "admin"}, meta()); !errors.Is(err, identity.ErrAlreadyMember) {
		t.Fatalf("invite a member: %v", err)
	}

	// Admins manage members but cannot hand out more than they hold.
	if err := k.ID.AddMemberRole(ctx, ana, o.ID, bia.AccountID, "admin"); err != nil {
		t.Fatal(err)
	}
	bia = k.relogin(t, "bia@example.com")
	if _, err := k.ID.Invite(ctx, bia, o.ID, identity.InviteInput{Email: "dan@example.com", Role: "owner"}, meta()); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("admin invites an owner: %v", err)
	}
	if err := k.ID.AddMemberRole(ctx, bia, o.ID, bia.AccountID, "owner"); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("admin makes herself owner: %v", err)
	}
	if err := k.ID.AddMemberRole(ctx, ana, o.ID, cid.AccountID, "member"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("role for a non-member: %v", err)
	}
	if err := k.ID.RemoveMember(ctx, bia, o.ID, ana.AccountID, meta()); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("admin removes the owner: %v", err)
	}
	if _, err := k.ID.RenameOrg(ctx, bia, o.ID, "Mine", meta()); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("admin renames: %v", err)
	}

	// Dan has no account: the invitation creates one, verified.
	tok = k.inviteToken(t, bia, o.ID, "dan@example.com", "member")
	if _, err := k.ID.RegisterInvited(ctx, identity.RegisterInvitedInput{Token: tok, Name: "Dan", Password: "short"}, meta()); !errors.Is(err, identity.ErrWeakPassword) {
		t.Fatalf("weak password: %v", err)
	}
	dan, err := k.ID.RegisterInvited(ctx, identity.RegisterInvitedInput{Token: tok, Name: "Dan", Password: pw}, meta())
	if err != nil || !dan.EmailVerified() {
		t.Fatalf("RegisterInvited = %+v, %v", dan, err)
	}
	if roles, _ := k.ID.RolesOf(ctx, dan.ID, o.ID); !slices.Equal(roles, []string{"member"}) {
		t.Fatalf("invited roles: %v", roles)
	}
	tok = k.inviteToken(t, ana, o.ID, "cid@example.com", "member")
	if _, err := k.ID.RegisterInvited(ctx, identity.RegisterInvitedInput{Token: tok, Password: pw}, meta()); !errors.Is(err, identity.ErrEmailTaken) {
		t.Fatalf("register an existing address: %v", err)
	}
	pending, err := k.ID.Invitations(ctx, ana, o.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("Invitations = %+v, %v", pending, err)
	}
	if err := k.ID.RevokeInvitation(ctx, ana, o.ID, pending[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.AcceptInvitation(ctx, cid, tok, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("revoked invitation: %v", err)
	}

	// The last owner stays.
	if err := k.ID.RemoveMemberRole(ctx, ana, o.ID, ana.AccountID, "owner"); !errors.Is(err, identity.ErrLastOwner) {
		t.Fatalf("drop the last owner role: %v", err)
	}
	if err := k.ID.RemoveMember(ctx, ana, o.ID, ana.AccountID, meta()); !errors.Is(err, identity.ErrLastOwner) {
		t.Fatalf("last owner leaves: %v", err)
	}
	if err := k.ID.DeleteAccount(ctx, ana, "ana@example.com", meta()); !errors.Is(err, identity.ErrLastOwner) {
		t.Fatalf("last owner deletes the account: %v", err)
	}
	// Anyone may leave.
	if err := k.ID.RemoveMember(ctx, bia, o.ID, bia.AccountID, meta()); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if _, err := k.ID.Org(ctx, k.relogin(t, "bia@example.com"), o.ID); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("after leaving: %v", err)
	}
	if ev := k.ev.last(identity.EventMemberRemoved); ev == nil || ev.AccountID != bia.AccountID {
		t.Fatalf("event: %+v", ev)
	}
}

func TestInvitationEdges(t *testing.T) {
	k := newOrgKit(t, identity.Config{})
	ana := k.user(t, "ana@example.com")
	o, _ := k.ID.CreateOrg(ctx, ana, "Acme", meta())
	bia := k.user(t, "bia@example.com")

	tok := k.inviteToken(t, ana, o.ID, "bia@example.com", "member")
	k.Clock.Advance(7*24*time.Hour + time.Second)
	if _, err := k.ID.AcceptInvitation(ctx, bia, tok, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("expired: %v", err)
	}
	ana = k.relogin(t, "ana@example.com")
	bia = k.relogin(t, "bia@example.com")
	old := k.inviteToken(t, ana, o.ID, "bia@example.com", "member")
	k.Mailer.Reset()
	tok = k.inviteToken(t, ana, o.ID, "bia@example.com", "member")
	if _, err := k.ID.AcceptInvitation(ctx, bia, old, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("replaced invitation: %v", err)
	}
	for _, bad := range []string{"", "x", strings.Repeat("a", 43)} {
		if _, err := k.ID.Invitation(ctx, bad); !errors.Is(err, identity.ErrTokenInvalid) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	// One winner.
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := k.ID.AcceptInvitation(ctx, bia, tok, meta()); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d winners", wins)
	}
	if _, err := k.ID.Invite(ctx, ana, o.ID, identity.InviteInput{Email: "x@example.com", Role: "ghost"}, meta()); !errors.Is(err, identity.ErrInvalidInput) {
		t.Fatalf("unknown role: %v", err)
	}
	if _, err := k.ID.Invite(ctx, ana, o.ID, identity.InviteInput{Email: "nope", Role: "member"}, meta()); !errors.Is(err, identity.ErrInvalidInput) {
		t.Fatalf("bad address: %v", err)
	}
}

func TestOrgCreationThrottle(t *testing.T) {
	k := newOrgKit(t, identity.Config{})
	ana := k.user(t, "ana@example.com")
	for i := range 10 {
		if _, err := k.ID.CreateOrg(ctx, ana, "Org", meta()); err != nil {
			t.Fatalf("org %d: %v", i, err)
		}
	}
	if _, err := k.ID.CreateOrg(ctx, ana, "Org", meta()); !errors.Is(err, identity.ErrTooManyAttempts) {
		t.Fatalf("11th org: %v", err)
	}
}

func newOrgServer(t *testing.T) (*orgKit, *identitytest.Client) {
	t.Helper()
	k := newOrgKit(t, identity.Config{Development: true})
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.ID.Mount(app, "/auth")
	api := app.Group("/api", k.ID.Middleware())
	api.Get("/posts", func(c *nitro.Ctx) error {
		p := identity.PrincipalFrom(c)
		// A wrapped context still carries the tenant (pgx.WithSetLocal, use cases).
		wrapped := context.WithValue(context.Context(c), struct{}{}, 1)
		return c.OK(nitro.Map{"tenant": c.TenantID(), "ctx_tenant": nitro.TenantFrom(wrapped), "key": p.APIKeyID, "user": c.UserID()})
	}, authz.Can("posts.read"))
	api.Post("/posts", okHandler, authz.Can("posts.write"))
	return k, identitytest.NewClient(t, identitytest.Serve(t, app))
}

func TestAPIKeys(t *testing.T) {
	k, c := newOrgServer(t)
	ana := k.user(t, "ana@example.com")
	o, _ := k.ID.CreateOrg(ctx, ana, "Acme", meta())
	ana = k.relogin(t, "ana@example.com")

	in := identity.APIKeyInput{Name: "CI", Permissions: []string{"posts.read", "posts.read"}}
	for name, bad := range map[string]identity.APIKeyInput{
		"no name":     {Permissions: []string{"posts.read"}},
		"no perms":    {Name: "x"},
		"unknown":     {Name: "x", Permissions: []string{"posts.delete"}},
		"wildcard":    {Name: "x", Permissions: []string{"*"}},
		"past expiry": {Name: "x", Permissions: []string{"posts.read"}, ExpiresAt: new(k.Clock.Now().Add(-time.Second))},
	} {
		if _, err := k.ID.CreateAPIKey(ctx, ana, o.ID, bad, meta()); !errors.Is(err, identity.ErrInvalidInput) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	key, err := k.ID.CreateAPIKey(ctx, ana, o.ID, in, meta())
	if err != nil || !strings.HasPrefix(key.Secret, "nk_") || len(key.Secret) != 46 || key.Hint != key.Secret[42:] || !slices.Equal(key.Permissions, []string{"posts.read"}) {
		t.Fatalf("CreateAPIKey = %+v, %v", key, err)
	}

	// The key works on app routes, with its permissions only.
	auth := []string{"Authorization", "Bearer " + key.Secret}
	r := c.Do("GET", "/api/posts", nil, auth...)
	if r.Status != 200 || r.Str("tenant") != o.ID || r.Str("ctx_tenant") != o.ID || r.Str("key") != key.ID || r.Str("user") != "" {
		t.Fatalf("GET with key: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/api/posts", nil, auth...); r.Status != 403 {
		t.Fatalf("POST beyond the key's permissions: %d %s", r.Status, r.Raw)
	}
	for _, path := range []string{"/auth/me", "/auth/orgs", "/auth/sessions"} {
		if r := c.Do("GET", path, nil, auth...); r.Status != 403 || r.Code() != "SESSION_REQUIRED" {
			t.Fatalf("%s with a key: %d %s", path, r.Status, r.Raw)
		}
	}
	if r := c.Do("GET", "/api/posts", nil, "Authorization", "Bearer nk_"+strings.Repeat("A", 43)); r.Status != 401 {
		t.Fatalf("unknown key: %d", r.Status)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if p, err := k.ID.AuthenticateAPIKey(ctx, key.Secret); err != nil || p.TenantID != o.ID {
				t.Errorf("concurrent auth: %+v, %v", p, err)
			}
		}()
	}
	wg.Wait()
	kp, _ := k.ID.AuthenticateAPIKey(ctx, key.Secret)
	if _, _, err := k.ID.Me(ctx, kp); !errors.Is(err, identity.ErrSessionRequired) {
		t.Fatalf("Me with a key: %v", err)
	}
	if _, err := k.ID.ChangePassword(ctx, kp, pw, pw+"x", meta()); !errors.Is(err, identity.ErrSessionRequired) {
		t.Fatalf("ChangePassword with a key: %v", err)
	}
	keys, err := k.ID.APIKeys(ctx, ana, o.ID)
	if err != nil || len(keys) != 1 || keys[0].LastUsedAt == nil {
		t.Fatalf("APIKeys = %+v, %v", keys, err)
	}

	// Escalation and sudo.
	tok := k.inviteToken(t, ana, o.ID, "bia@example.com", "admin")
	bia := k.user(t, "bia@example.com")
	if _, err := k.ID.AcceptInvitation(ctx, bia, tok, meta()); err != nil {
		t.Fatal(err)
	}
	bia = k.relogin(t, "bia@example.com")
	if _, err := k.ID.CreateAPIKey(ctx, bia, o.ID, in, meta()); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("admin without api_keys.manage: %v", err)
	}
	k.Clock.Advance(11 * time.Minute)
	if _, err := k.ID.CreateAPIKey(ctx, ana, o.ID, in, meta()); !errors.Is(err, identity.ErrReauthRequired) {
		t.Fatalf("without sudo: %v", err)
	}

	// Revocation and expiry.
	if err := k.ID.RevokeAPIKey(ctx, ana, o.ID, key.ID, meta()); err != nil {
		t.Fatal(err)
	}
	if r := c.Do("GET", "/api/posts", nil, auth...); r.Status != 401 {
		t.Fatalf("revoked key: %d", r.Status)
	}
	if err := k.ID.RevokeAPIKey(ctx, ana, o.ID, key.ID, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("revoke twice: %v", err)
	}
	ana = k.relogin(t, "ana@example.com")
	exp := k.Clock.Now().Add(time.Hour)
	short, err := k.ID.CreateAPIKey(ctx, ana, o.ID, identity.APIKeyInput{Name: "short", Permissions: []string{"posts.*"}, ExpiresAt: &exp}, meta())
	if err != nil {
		t.Fatal(err)
	}
	if r := c.Do("POST", "/api/posts", nil, "Authorization", "Bearer "+short.Secret); r.Status != 200 {
		t.Fatalf("resource wildcard: %d %s", r.Status, r.Raw)
	}
	k.Clock.Advance(time.Hour)
	if r := c.Do("POST", "/api/posts", nil, "Authorization", "Bearer "+short.Secret); r.Status != 401 {
		t.Fatalf("expired key: %d", r.Status)
	}
}

func TestOrgsHTTP(t *testing.T) {
	k, c := newOrgServer(t)
	srv := &server{k: k.Kit}
	srv.url = c.Base
	srv.signUp(t, c, "ana@example.com")
	c.Headers["Sec-Fetch-Site"] = "same-origin"
	if r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw}); r.Status != 200 {
		t.Fatalf("login: %d", r.Status)
	}
	r := c.Do("POST", "/auth/orgs", map[string]any{"name": "Acme"})
	org, _ := r.Body["org"].(map[string]any)
	if r.Status != 201 || org["name"] != "Acme" {
		t.Fatalf("create: %d %s", r.Status, r.Raw)
	}
	oid := org["id"].(string)
	if r := c.Do("GET", "/auth/orgs", nil); r.Status != 200 || len(r.Body["orgs"].([]any)) != 1 {
		t.Fatalf("list: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("PATCH", "/auth/orgs/"+oid, map[string]any{"name": "Acme 2"}); r.Status != 200 {
		t.Fatalf("rename: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/orgs/"+oid+"/invitations", map[string]any{"email": "bia@example.com", "role": "member"}); r.Status != 201 {
		t.Fatalf("invite: %d %s", r.Status, r.Raw)
	}
	k.ID.Flush()
	tok := k.Mailer.Token("bia@example.com", identity.MailInvitation)
	anon := identitytest.NewClient(t, c.Base)
	if r := anon.Do("POST", "/auth/invitations/info", map[string]any{"token": tok}); r.Status != 200 {
		t.Fatalf("info: %d %s", r.Status, r.Raw)
	}
	if r := anon.Do("POST", "/auth/invitations/register", map[string]any{"token": tok, "name": "Bia", "password": pw}); r.Status != 201 {
		t.Fatalf("register: %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/auth/orgs/"+oid+"/members", nil)
	if list, _ := r.Body["members"].([]any); r.Status != 200 || len(list) != 2 {
		t.Fatalf("members: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/auth/orgs/"+oid+"/api-keys", map[string]any{"name": "CI", "permissions": []string{"posts.read"}})
	ak, _ := r.Body["api_key"].(map[string]any)
	if r.Status != 201 || r.Header.Get("Cache-Control") != "no-store" || !strings.HasPrefix(ak["secret"].(string), "nk_") || ak["hash"] != nil {
		t.Fatalf("api key: %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/auth/orgs/"+oid+"/api-keys", nil)
	if list, _ := r.Body["api_keys"].([]any); r.Status != 200 || len(list) != 1 || strings.Contains(string(r.Raw), "secret") {
		t.Fatalf("list keys: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("DELETE", "/auth/orgs/"+oid+"/api-keys/"+ak["id"].(string), nil); r.Status != 204 {
		t.Fatalf("revoke: %d %s", r.Status, r.Raw)
	}
	if r := anon.Do("GET", "/auth/orgs/"+oid, nil); r.Status != 401 {
		t.Fatalf("anonymous: %d", r.Status)
	}
}

// TestImportedBcryptAccount follows the AuthRoutes migration notes: an
// account copied with its bcrypt hash signs in and is re-hashed.
func TestImportedBcryptAccount(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	now := k.Clock.Now()
	a := &identity.Account{ID: nitrouuid.NewString(), Email: "old@example.com", Name: "Old", PasswordHash: string(b),
		Status: identity.StatusActive, EmailVerifiedAt: &now, CreatedAt: now, UpdatedAt: now}
	if err := k.Store.CreateAccount(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := k.Store.AssignRole(ctx, a.ID, "editor", ""); err != nil {
		t.Fatal(err)
	}
	login(t, k, "old@example.com", identity.KindToken)
	got, err := k.Store.AccountByID(ctx, a.ID)
	if err != nil || !strings.HasPrefix(got.PasswordHash, "$argon2id$") {
		t.Fatalf("not re-hashed: %q, %v", got.PasswordHash, err)
	}
	login(t, k, "old@example.com", identity.KindToken)
}

// TestRoleGrantsNeedSudo: inviting (the invitation grants a role) and
// adding a role need a recent password confirmation, like API keys.
func TestRoleGrantsNeedSudo(t *testing.T) {
	k := newOrgKit(t, identity.Config{})
	ana := k.user(t, "ana@example.com")
	o, err := k.ID.CreateOrg(ctx, ana, "Acme", meta())
	if err != nil {
		t.Fatal(err)
	}
	ana = k.relogin(t, "ana@example.com")
	bob := k.user(t, "bob@example.com")
	if _, err := k.ID.AcceptInvitation(ctx, bob, k.inviteToken(t, ana, o.ID, "bob@example.com", "member"), meta()); err != nil {
		t.Fatal(err)
	}
	b, _ := k.ID.AccountByEmail(ctx, "bob@example.com")

	k.Clock.Advance(11 * time.Minute) // past the 10-minute sudo window
	if _, err := k.ID.Invite(ctx, ana, o.ID, identity.InviteInput{Email: "cid@example.com", Role: "owner"}, meta()); !errors.Is(err, identity.ErrReauthRequired) {
		t.Fatalf("Invite with a stale session: %v", err)
	}
	if err := k.ID.AddMemberRole(ctx, ana, o.ID, b.ID, "owner"); !errors.Is(err, identity.ErrReauthRequired) {
		t.Fatalf("AddMemberRole with a stale session: %v", err)
	}
	if _, err := k.ID.ConfirmPassword(ctx, ana, pw, meta()); err != nil {
		t.Fatal(err)
	}
	if err := k.ID.AddMemberRole(ctx, ana, o.ID, b.ID, "admin"); err != nil {
		t.Fatalf("AddMemberRole after sudo: %v", err)
	}
}

func TestAPIKeyPrefixAndLegacyKeys(t *testing.T) {
	legacy := func(s string) bool {
		rest, ok := strings.CutPrefix(s, "ak_")
		if !ok || len(rest) != 48 {
			return false
		}
		_, err := hex.DecodeString(rest)
		return err == nil
	}
	k := newOrgKit(t, identity.Config{APIKeyPrefix: "ak_", LegacyAPIKey: legacy})
	ana := k.user(t, "ana@example.com")
	o, _ := k.ID.CreateOrg(ctx, ana, "Acme", meta())
	ana = k.relogin(t, "ana@example.com")

	key, err := k.ID.CreateAPIKey(ctx, ana, o.ID, identity.APIKeyInput{Name: "CI", Permissions: []string{"posts.read"}}, meta())
	if err != nil || !strings.HasPrefix(key.Secret, "ak_") || len(key.Secret) != 46 {
		t.Fatalf("CreateAPIKey = %+v, %v", key, err)
	}
	if p, err := k.ID.AuthenticateAPIKey(ctx, key.Secret); err != nil || p.APIKeyID != key.ID {
		t.Fatalf("new key: %+v, %v", p, err)
	}

	// A key imported from the previous system: same hash, other shape.
	old := "ak_" + strings.Repeat("ab12", 12)
	sum := sha256.Sum256([]byte(old))
	imported := &identity.APIKey{ID: "imported-1", OrgID: o.ID, Name: "old", Hash: hex.EncodeToString(sum[:]), Hint: old[len(old)-4:],
		Permissions: []string{"posts.read"}, CreatedBy: ana.AccountID, CreatedAt: k.Clock.Now()}
	if err := k.Store.CreateAPIKey(ctx, imported); err != nil {
		t.Fatal(err)
	}
	if p, err := k.ID.AuthenticateAPIKey(ctx, old); err != nil || p.APIKeyID != "imported-1" || p.TenantID != o.ID {
		t.Fatalf("legacy key: %+v, %v", p, err)
	}
	for _, bad := range []string{"nk_" + strings.Repeat("a", 43), old + "00", "ak_" + strings.Repeat("zz", 24), old[:20]} {
		if _, err := k.ID.AuthenticateAPIKey(ctx, bad); !errors.Is(err, identity.ErrUnauthenticated) {
			t.Fatalf("%q: %v", bad, err)
		}
	}

	// Without the legacy hook, the old shape is not even looked up.
	plain := newOrgKit(t, identity.Config{APIKeyPrefix: "ak_"})
	if _, err := plain.ID.AuthenticateAPIKey(ctx, old); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("legacy key without the hook: %v", err)
	}
}

func TestAPIKeyPrefixValidation(t *testing.T) {
	for _, p := range []string{"ak", "Ak_", "_", "a-b_", "toolong1_", "1k_"} {
		cfg := identity.Config{Secret: identitytest.Secret, APIKeyPrefix: p}
		if _, err := identity.New(cfg); err == nil || !strings.Contains(err.Error(), "APIKeyPrefix") {
			t.Fatalf("%q: %v", p, err)
		}
	}
}

// An organization's invitations carry its brand: the app's name and its
// own front end in the link; a brand without a valid URL keeps the
// instance's.
func TestInvitationMailBrand(t *testing.T) {
	ev := &events{}
	az := authz.MustNew(orgPerms, orgRoles, authz.BypassRoles("root"))
	brands := map[string]identity.MailBrand{}
	k := &orgKit{Kit: identitytest.New(t, identity.Config{}, identity.WithAuthorizer(az), identity.WithOrganizations("owner"),
		identity.WithHooks(identity.Hooks{OnEvent: ev.hook}),
		identity.WithMailBrand(func(_ context.Context, orgID string) identity.MailBrand { return brands[orgID] })), ev: ev}
	ana := k.user(t, "ana@example.com")
	o, err := k.ID.CreateOrg(ctx, ana, "Acme", meta())
	if err != nil {
		t.Fatal(err)
	}
	ana = k.relogin(t, "ana@example.com")
	brands[o.ID] = identity.MailBrand{App: "Reseller DB", AppURL: "https://console.reseller.com/ignored?x=1"}
	k.inviteToken(t, ana, o.ID, "bia@example.com", "member")
	m := k.Mailer.To("bia@example.com", identity.MailInvitation)[0]
	if !strings.HasPrefix(m.Link, "https://console.reseller.com/") || !strings.Contains(m.Text, "Reseller DB") || m.OrgID != o.ID {
		t.Fatalf("%+v", m)
	}
	brands[o.ID] = identity.MailBrand{AppURL: "javascript:alert(1)"}
	k.inviteToken(t, ana, o.ID, "dan@example.com", "member")
	if m := k.Mailer.To("dan@example.com", identity.MailInvitation)[0]; !strings.HasPrefix(m.Link, "https://app.test/") || strings.Contains(m.Text, "Reseller") {
		t.Fatalf("%+v", m)
	}
}

func TestMiddlewarePutsSessionTenantInContext(t *testing.T) {
	k, c := newOrgServer(t)
	ana := k.user(t, "ana@example.com")
	o, err := k.ID.CreateOrg(ctx, ana, "Acme", meta())
	if err != nil {
		t.Fatal(err)
	}
	cr, err := k.ID.SwitchTenant(ctx, k.relogin(t, "ana@example.com"), o.ID, meta())
	if err != nil {
		t.Fatal(err)
	}
	r := c.Do("GET", "/api/posts", nil, "Authorization", "Bearer "+cr.AccessToken)
	if r.Status != 200 || r.Str("tenant") != o.ID || r.Str("ctx_tenant") != o.ID {
		t.Fatalf("GET with session: %d %s", r.Status, r.Raw)
	}
}

func TestWithoutOrgCreation(t *testing.T) {
	az := authz.MustNew(orgPerms, orgRoles)
	k := identitytest.New(t, identity.Config{Development: true}, identity.WithAuthorizer(az),
		identity.WithOrganizations("owner"), identity.WithoutOrgCreation())
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.ID.Mount(app, "/auth")
	c := identitytest.NewClient(t, identitytest.Serve(t, app))
	srv := &server{k: k}
	srv.url = c.Base
	srv.signUp(t, c, "ana@example.com")
	c.Headers["Sec-Fetch-Site"] = "same-origin"
	if r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw}); r.Status != 200 {
		t.Fatalf("login: %d", r.Status)
	}
	if r := c.Do("POST", "/auth/orgs", map[string]any{"name": "Acme"}); r.Status != 404 && r.Status != 405 {
		t.Fatalf("POST /auth/orgs = %d, want 404/405 %s", r.Status, r.Raw)
	}
	// The app still creates organizations, and the other routes stay mounted.
	ana := principal(t, k, login(t, k, "ana@example.com", identity.KindToken))
	if _, err := k.ID.CreateOrg(ctx, ana, "Acme", meta()); err != nil {
		t.Fatal(err)
	}
	if r := c.Do("GET", "/auth/orgs", nil); r.Status != 200 || len(r.Body["orgs"].([]any)) != 1 {
		t.Fatalf("list: %d %s", r.Status, r.Raw)
	}
}

func TestCreateAccountAndOrgFor(t *testing.T) {
	k := newOrgKit(t, identity.Config{Development: true})

	// Verified: no e-mail, logs in right away.
	a, err := k.ID.CreateAccount(ctx, identity.AccountInput{Email: "Dona@Example.com", Name: "Dona", Password: pw, EmailVerified: true}, meta())
	if err != nil || a.Email != "dona@example.com" || !a.EmailVerified() {
		t.Fatalf("CreateAccount: %+v %v", a, err)
	}
	k.ID.Flush()
	if n := len(k.Mailer.To("dona@example.com")); n != 0 {
		t.Fatalf("verified account got %d e-mails", n)
	}
	if _, err := k.ID.CreateAccount(ctx, identity.AccountInput{Email: "dona@example.com", Name: "X", Password: pw}, meta()); !errors.Is(err, identity.ErrEmailTaken) {
		t.Fatalf("taken: %v", err)
	}
	// Unverified: a verification e-mail goes out.
	if _, err := k.ID.CreateAccount(ctx, identity.AccountInput{Email: "novo@example.com", Name: "Novo", Password: pw}, meta()); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	if k.Mailer.Token("novo@example.com", identity.MailVerifyEmail) == "" {
		t.Fatal("no verification e-mail")
	}

	const preset = "0193a000-0000-7000-8000-0000000000aa"
	o, err := k.ID.CreateOrgFor(ctx, a.ID, identity.OrgInput{Name: "Acme", ID: preset}, meta())
	if err != nil || o.ID != preset {
		t.Fatalf("CreateOrgFor: %+v %v", o, err)
	}
	if roles, _ := k.ID.RolesOf(ctx, a.ID, preset); len(roles) != 1 || roles[0] != "owner" {
		t.Fatalf("owner roles: %v", roles)
	}
	if _, err := k.ID.CreateOrgFor(ctx, a.ID, identity.OrgInput{Name: "X", ID: "not-a-uuid"}, meta()); err == nil {
		t.Fatal("invalid preset id accepted")
	}
	if _, err := k.ID.CreateOrgFor(ctx, "missing", identity.OrgInput{Name: "X"}, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("missing owner: %v", err)
	}
	// CreateOrgWith ignores a preset id.
	p := k.relogin(t, "dona@example.com")
	o2, err := k.ID.CreateOrgWith(ctx, p, identity.OrgInput{Name: "Beta", ID: preset}, meta())
	if err != nil || o2.ID == preset {
		t.Fatalf("CreateOrgWith: %+v %v", o2, err)
	}
}

// The *For variants act on the application's authority: no session or
// permission, but the same membership, role and last-owner rules.
func TestMembershipOnAppAuthority(t *testing.T) {
	k := newOrgKit(t, identity.Config{})
	ana := k.user(t, "ana@example.com")
	o, _ := k.ID.CreateOrg(ctx, ana, "Acme", meta())
	bia := k.user(t, "bia@example.com")

	if _, err := k.ID.InviteFor(ctx, o.ID, ana.AccountID, identity.InviteInput{Email: "bia@example.com", Role: "nope"}, meta()); err == nil {
		t.Fatal("unknown role accepted")
	}
	if _, err := k.ID.InviteFor(ctx, "00000000-0000-0000-0000-000000000000", ana.AccountID, identity.InviteInput{Email: "bia@example.com", Role: "member"}, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("unknown org: %v", err)
	}
	inv, err := k.ID.InviteFor(ctx, o.ID, ana.AccountID, identity.InviteInput{Email: "BIA@example.com", Role: "admin"}, meta())
	if err != nil || inv.InvitedBy != ana.AccountID || inv.Email != "bia@example.com" {
		t.Fatalf("InviteFor = %+v %v", inv, err)
	}
	if err := k.ID.RevokeInvitationFor(ctx, o.ID, inv.ID); err != nil {
		t.Fatal(err)
	}
	if err := k.ID.RevokeInvitationFor(ctx, o.ID, inv.ID); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("revoked twice: %v", err)
	}
	k.ID.Flush()
	k.Mailer.Reset()
	inv, err = k.ID.InviteFor(ctx, o.ID, ana.AccountID, identity.InviteInput{Email: "bia@example.com", Role: "admin"}, meta())
	if err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	// The returned Link carries the same token as the e-mail, so it can be handed over by another channel.
	tok := k.Mailer.Token("bia@example.com", identity.MailInvitation)
	if !strings.HasSuffix(inv.Link, "?token="+url.QueryEscape(tok)) || !strings.Contains(inv.Link, "/invitations/accept") {
		t.Fatalf("Link = %q, token %q", inv.Link, tok)
	}
	if _, err := k.ID.AcceptInvitation(ctx, bia, tok, meta()); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.InviteFor(ctx, o.ID, ana.AccountID, identity.InviteInput{Email: "bia@example.com", Role: "member"}, meta()); !errors.Is(err, identity.ErrAlreadyMember) {
		t.Fatalf("member invited again: %v", err)
	}
	if err := k.ID.SetMemberRoleFor(ctx, o.ID, ana.AccountID, "admin", meta()); !errors.Is(err, identity.ErrLastOwner) {
		t.Fatalf("last owner demoted: %v", err)
	}
	if err := k.ID.SetMemberRoleFor(ctx, o.ID, bia.AccountID, "ghost", meta()); err == nil {
		t.Fatal("an unknown role was assigned")
	}
	if err := k.ID.SetMemberRoleFor(ctx, o.ID, "00000000-0000-7000-8000-000000000000", "member", meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("role of a non-member: %v", err)
	}
	for _, role := range []string{"member", "member", "admin"} {
		if err := k.ID.SetMemberRoleFor(ctx, o.ID, bia.AccountID, role, meta()); err != nil {
			t.Fatal(err)
		}
		if roles, _ := k.ID.RolesOf(ctx, bia.AccountID, o.ID); len(roles) != 1 || roles[0] != role {
			t.Fatalf("roles after SetMemberRoleFor(%s): %v", role, roles)
		}
	}
	if list, err := k.ID.ListOrgs(ctx, "", 0); err != nil || len(list) != 1 || list[0].ID != o.ID {
		t.Fatalf("ListOrgs = %v %v", list, err)
	}
	if err := k.ID.RemoveMemberFor(ctx, o.ID, ana.AccountID, bia.AccountID, meta()); !errors.Is(err, identity.ErrLastOwner) {
		t.Fatalf("last owner removed: %v", err)
	}
	if err := k.ID.RemoveMemberFor(ctx, o.ID, bia.AccountID, ana.AccountID, meta()); err != nil {
		t.Fatal(err)
	}
	if roles, _ := k.ID.RolesOf(ctx, bia.AccountID, o.ID); len(roles) != 0 {
		t.Fatalf("roles after RemoveMemberFor: %v", roles)
	}
	if err := k.ID.RemoveMemberFor(ctx, o.ID, bia.AccountID, ana.AccountID, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
}
