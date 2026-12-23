package scim_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/scim"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/scim/scimtest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

var ctx = context.Background()

const pw = "correct horse battery staple 42"

var perms = authz.Define(append(identity.OrgResources(), authz.Resource("db", "read", "write"))...)

var roles = authz.Roles{
	"owner":     {"orgs.*", "members.*", "api_keys.*", "db.*"},
	"admin":     {"members.*", "db.*"},
	"developer": {"db.*"},
	"viewer":    {"db.read"},
}

type env struct {
	k    *identitytest.Kit
	s    *scim.Service
	web  *identitytest.Client
	idp  *identitytest.Client
	base string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	k := identitytest.New(t, identity.Config{IPRateLimit: -1}, identity.WithAuthorizer(authz.MustNew(perms, roles)), identity.WithOrganizations("owner"))
	s, err := scim.New(k.ID, scim.WithRoles("admin", "developer", "viewer"))
	if err != nil {
		t.Fatal(err)
	}
	app := nitro.New()
	k.ID.Mount(app, "/auth")
	s.MountSettings(app, "/auth")
	s.Mount(app, "/scim/v2", "https://api.test/scim/v2")
	base := identitytest.Serve(t, app)
	return &env{k: k, s: s, web: identitytest.NewClient(t, base), idp: identitytest.NewClient(t, base), base: base}
}

func (e *env) login(t *testing.T, addr string) (*identity.Principal, []string) {
	t.Helper()
	if _, err := e.k.ID.AccountByEmail(ctx, addr); err != nil {
		if err := e.k.ID.Register(ctx, identity.RegisterInput{Email: addr, Password: pw, Name: "X"}, identity.Meta{}); err != nil {
			t.Fatal(err)
		}
		e.k.ID.Flush()
		if err := e.k.ID.VerifyEmail(ctx, e.k.Mailer.Token(addr, identity.MailVerifyEmail)); err != nil {
			t.Fatal(err)
		}
	}
	cr, err := e.k.ID.Login(ctx, identity.LoginInput{Email: addr, Password: pw, Kind: identity.KindToken}, identity.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.k.ID.AuthenticateBearer(ctx, cr.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	return p, []string{"Authorization", "Bearer " + cr.AccessToken}
}

// org creates an organization owned by addr, turns provisioning on and
// returns the org id and the SCIM token.
func (e *env) org(t *testing.T, owner string, groups map[string]string) (string, []string) {
	t.Helper()
	p, h := e.login(t, owner)
	o, err := e.k.ID.CreateOrg(ctx, p, "Acme "+owner, identity.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	_, h = e.login(t, owner)
	r := e.web.Do("PUT", "/auth/orgs/"+o.ID+"/scim", map[string]any{"default_role": "viewer", "group_roles": groups}, h...)
	if r.Status != 200 || r.Body["enabled"] != true {
		t.Fatalf("configure = %d %s", r.Status, r.Raw)
	}
	r = e.web.Do("POST", "/auth/orgs/"+o.ID+"/scim/token", nil, h...)
	tok := r.Str("token")
	if r.Status != 201 || !strings.HasPrefix(tok, "scim_") {
		t.Fatalf("token = %d %s", r.Status, r.Raw)
	}
	return o.ID, []string{"Authorization", "Bearer " + tok}
}

func (e *env) roles(t *testing.T, addr, orgID string) []string {
	t.Helper()
	a, err := e.k.ID.AccountByEmail(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.k.ID.RolesOf(ctx, a.ID, orgID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// join signs addr up and accepts its latest invitation.
func (e *env) join(t *testing.T, addr string) {
	t.Helper()
	e.k.ID.Flush()
	token := e.k.Mailer.Token(addr, identity.MailInvitation)
	if token == "" {
		t.Fatalf("no invitation to %s", addr)
	}
	p, _ := e.login(t, addr)
	if _, err := e.k.ID.AcceptInvitation(ctx, p, token, identity.Meta{}); err != nil {
		t.Fatalf("accept: %v", err)
	}
}

func TestProvisioningLifecycle(t *testing.T) {
	e := newEnv(t)
	orgID, tok := e.org(t, "ana@example.com", map[string]string{"Engineers": "developer", "IT Admins": "admin"})

	// Entra creates a user: an invitation with the default role.
	r := e.idp.Do("POST", "/scim/v2/Users", map[string]any{
		"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:User"}, "userName": "Bob@Example.com", "externalId": "e-1",
		"name": map[string]string{"givenName": "Bob", "familyName": "B"}, "active": true,
	}, tok...)
	if r.Status != 201 || r.Str("id") == "" || r.Header.Get("Content-Type") != "application/scim+json" {
		t.Fatalf("create user = %d %s", r.Status, r.Raw)
	}
	bob := r.Str("id")
	if r := e.idp.Do("POST", "/scim/v2/Users", map[string]any{"userName": "bob@example.com"}, tok...); r.Status != 409 || r.Str("scimType") != "uniqueness" {
		t.Fatalf("duplicate = %d %s", r.Status, r.Raw)
	}
	e.join(t, "bob@example.com")
	if got := e.roles(t, "bob@example.com", orgID); !slices.Equal(got, []string{"viewer"}) {
		t.Fatalf("bob joined as %v", got)
	}

	// A mapped group gives its role; the most privileged group wins.
	r = e.idp.Do("POST", "/scim/v2/Groups", map[string]any{"displayName": "engineers", "members": []map[string]string{{"value": bob}}}, tok...)
	if r.Status != 201 {
		t.Fatalf("create group = %d %s", r.Status, r.Raw)
	}
	eng := r.Str("id")
	if got := e.roles(t, "bob@example.com", orgID); !slices.Equal(got, []string{"developer"}) {
		t.Fatalf("in Engineers: %v", got)
	}
	r = e.idp.Do("POST", "/scim/v2/Groups", map[string]any{"displayName": "IT Admins"}, tok...)
	adm := r.Str("id")
	r = e.idp.Do("PATCH", "/scim/v2/Groups/"+adm, map[string]any{"Operations": []map[string]any{{"op": "Add", "path": "members", "value": []map[string]string{{"value": bob}}}}}, tok...)
	if r.Status != 200 || len(r.Body["members"].([]any)) != 1 {
		t.Fatalf("patch group = %d %s", r.Status, r.Raw)
	}
	if got := e.roles(t, "bob@example.com", orgID); !slices.Equal(got, []string{"admin"}) {
		t.Fatalf("in IT Admins: %v", got)
	}
	r = e.idp.Do("PATCH", "/scim/v2/Groups/"+adm, map[string]any{"Operations": []map[string]any{{"op": "remove", "path": fmt.Sprintf(`members[value eq "%s"]`, bob)}}}, tok...)
	if got := e.roles(t, "bob@example.com", orgID); r.Status != 200 || !slices.Equal(got, []string{"developer"}) {
		t.Fatalf("out of IT Admins: %d %v", r.Status, got)
	}
	r = e.idp.Do("GET", "/scim/v2/Users/"+bob, nil, tok...)
	if groups := r.Body["groups"].([]any); len(groups) != 1 || groups[0].(map[string]any)["value"] != eng {
		t.Fatalf("user groups = %s", r.Raw)
	}

	// Entra deactivates with a string boolean: bob leaves.
	r = e.idp.Do("PATCH", "/scim/v2/Users/"+bob, map[string]any{"Operations": []map[string]any{{"op": "Replace", "path": "active", "value": "False"}}}, tok...)
	if r.Status != 200 || r.Body["active"] != false {
		t.Fatalf("deactivate = %d %s", r.Status, r.Raw)
	}
	if got := e.roles(t, "bob@example.com", orgID); len(got) != 0 {
		t.Fatalf("deactivated bob holds %v", got)
	}
	// Okta reactivates without a path: invited again with the group's role.
	e.k.Mailer.Reset()
	r = e.idp.Do("PATCH", "/scim/v2/Users/"+bob, map[string]any{"Operations": []map[string]any{{"op": "replace", "value": map[string]any{"active": true}}}}, tok...)
	if r.Status != 200 {
		t.Fatalf("reactivate = %d %s", r.Status, r.Raw)
	}
	e.join(t, "bob@example.com")
	if got := e.roles(t, "bob@example.com", orgID); !slices.Equal(got, []string{"developer"}) {
		t.Fatalf("rejoined as %v", got)
	}
	// Deleting the group falls back to the default role.
	if r := e.idp.Do("DELETE", "/scim/v2/Groups/"+eng, nil, tok...); r.Status != 204 {
		t.Fatalf("delete group = %d", r.Status)
	}
	if got := e.roles(t, "bob@example.com", orgID); !slices.Equal(got, []string{"viewer"}) {
		t.Fatalf("after deleting the group: %v", got)
	}
	// Deleting the user removes the membership.
	if r := e.idp.Do("DELETE", "/scim/v2/Users/"+bob, nil, tok...); r.Status != 204 {
		t.Fatalf("delete user = %d", r.Status)
	}
	if got := e.roles(t, "bob@example.com", orgID); len(got) != 0 {
		t.Fatalf("deleted bob holds %v", got)
	}
	if r := e.idp.Do("GET", "/scim/v2/Users/"+bob, nil, tok...); r.Status != 404 || r.Str("status") != "404" {
		t.Fatalf("deleted user = %d %s", r.Status, r.Raw)
	}

	// Owners are never touched; inactive users never invited.
	r = e.idp.Do("POST", "/scim/v2/Users", map[string]any{"userName": "ana@example.com"}, tok...)
	ana := r.Str("id")
	e.idp.Do("PATCH", "/scim/v2/Users/"+ana, map[string]any{"Operations": []map[string]any{{"op": "replace", "path": "active", "value": false}}}, tok...)
	if got := e.roles(t, "ana@example.com", orgID); !slices.Equal(got, []string{"owner"}) {
		t.Fatalf("owner after deactivation: %v", got)
	}
	e.k.Mailer.Reset()
	e.idp.Do("POST", "/scim/v2/Users", map[string]any{"userName": "carl@example.com", "active": false}, tok...)
	e.k.ID.Flush()
	if len(e.k.Mailer.To("carl@example.com")) != 0 {
		t.Fatal("an inactive user was invited")
	}
	// A userName that is not an address uses the primary e-mail.
	r = e.idp.Do("POST", "/scim/v2/Users", map[string]any{"userName": "DOMAIN\\dave", "emails": []map[string]any{{"value": "x@other.test"}, {"value": "dave@example.com", "primary": true}}}, tok...)
	if r.Status != 201 {
		t.Fatalf("UPN user = %d %s", r.Status, r.Raw)
	}
	e.k.ID.Flush()
	if len(e.k.Mailer.To("dave@example.com", identity.MailInvitation)) != 1 {
		t.Fatal("dave was not invited")
	}
	if r := e.idp.Do("POST", "/scim/v2/Users", map[string]any{"userName": "nobody"}, tok...); r.Status != 400 || r.Str("scimType") != "invalidValue" {
		t.Fatalf("no address = %d %s", r.Status, r.Raw)
	}
}

func TestListsAndFilters(t *testing.T) {
	e := newEnv(t)
	_, tok := e.org(t, "ana@example.com", nil)
	for i := range 5 {
		e.idp.Do("POST", "/scim/v2/Users", map[string]any{"userName": fmt.Sprintf("u%d@example.com", i), "externalId": fmt.Sprintf("x%d", i)}, tok...)
	}
	r := e.idp.Do("GET", `/scim/v2/Users?filter=userName+eq+"U3@EXAMPLE.com"`, nil, tok...)
	if r.Status != 200 || r.Body["totalResults"] != 1.0 {
		t.Fatalf("filter = %d %s", r.Status, r.Raw)
	}
	r = e.idp.Do("GET", `/scim/v2/Users?filter=externalId+eq+"x4"`, nil, tok...)
	if r.Body["totalResults"] != 1.0 {
		t.Fatalf("externalId filter = %s", r.Raw)
	}
	r = e.idp.Do("GET", "/scim/v2/Users?startIndex=4&count=10", nil, tok...)
	if r.Body["totalResults"] != 5.0 || r.Body["itemsPerPage"] != 2.0 || r.Body["startIndex"] != 4.0 {
		t.Fatalf("page = %s", r.Raw)
	}
	r = e.idp.Do("GET", "/scim/v2/Users?count=0", nil, tok...)
	if r.Body["totalResults"] != 5.0 || r.Body["itemsPerPage"] != 0.0 {
		t.Fatalf("count=0 = %s", r.Raw)
	}
	if r := e.idp.Do("GET", `/scim/v2/Users?filter=title+co+"x"`, nil, tok...); r.Status != 400 || r.Str("scimType") != "invalidFilter" {
		t.Fatalf("bad filter = %d %s", r.Status, r.Raw)
	}
	for _, p := range []string{"/scim/v2/ServiceProviderConfig", "/scim/v2/ResourceTypes", "/scim/v2/Schemas"} {
		if r := e.idp.Do("GET", p, nil, tok...); r.Status != 200 {
			t.Fatalf("%s = %d", p, r.Status)
		}
	}
	if r := e.idp.Do("POST", "/scim/v2/Users", nil, append(tok, "Content-Type", "application/scim+json")...); r.Status != 400 {
		t.Fatalf("empty body = %d", r.Status)
	}
}

func TestTokensAndIsolation(t *testing.T) {
	e := newEnv(t)
	org1, tok1 := e.org(t, "ana@example.com", nil)
	_, tok2 := e.org(t, "zed@example.com", nil)
	r := e.idp.Do("POST", "/scim/v2/Users", map[string]any{"userName": "bob@example.com"}, tok1...)
	bob := r.Str("id")
	if r := e.idp.Do("GET", "/scim/v2/Users/"+bob, nil, tok2...); r.Status != 404 {
		t.Fatalf("another org's user = %d", r.Status)
	}
	if r := e.idp.Do("DELETE", "/scim/v2/Users/"+bob, nil, tok2...); r.Status != 404 {
		t.Fatalf("delete another org's user = %d", r.Status)
	}
	if r := e.idp.Do("GET", "/scim/v2/Users", nil, tok2...); r.Body["totalResults"] != 0.0 {
		t.Fatalf("org2 lists %s", r.Raw)
	}
	// Bad tokens: 401, then throttled.
	for i := range 30 {
		if r := e.idp.Do("GET", "/scim/v2/Users", nil, "Authorization", fmt.Sprintf("Bearer scim_wrong%d", i)); r.Status != 401 || r.Header.Get("WWW-Authenticate") == "" {
			t.Fatalf("bad token = %d", r.Status)
		}
	}
	if r := e.idp.Do("GET", "/scim/v2/Users", nil, tok1...); r.Status != 429 {
		t.Fatalf("after many failures = %d", r.Status)
	}
	e.k.Clock.Advance(2 * 60e9)
	// Rotation retires the old token; disabling retires every token.
	_, h := e.login(t, "ana@example.com")
	r = e.web.Do("POST", "/auth/orgs/"+org1+"/scim/token", nil, h...)
	newTok := []string{"Authorization", "Bearer " + r.Str("token")}
	if r := e.idp.Do("GET", "/scim/v2/Users", nil, tok1...); r.Status != 401 {
		t.Fatalf("rotated token = %d", r.Status)
	}
	if r := e.idp.Do("GET", "/scim/v2/Users", nil, newTok...); r.Status != 200 || r.Body["totalResults"] != 1.0 {
		t.Fatalf("new token = %d %s", r.Status, r.Raw)
	}
	r = e.web.Do("GET", "/auth/orgs/"+org1+"/scim", nil, h...)
	if r.Status != 200 || r.Body["token_hint"] == "" || r.Body["last_used_at"] == nil {
		t.Fatalf("settings = %d %s", r.Status, r.Raw)
	}
	if r := e.web.Do("DELETE", "/auth/orgs/"+org1+"/scim", nil, h...); r.Status != 204 {
		t.Fatalf("disable = %d", r.Status)
	}
	if r := e.idp.Do("GET", "/scim/v2/Users", nil, newTok...); r.Status != 401 {
		t.Fatalf("token after disabling = %d", r.Status)
	}
	if r := e.web.Do("GET", "/auth/orgs/"+org1+"/scim", nil, h...); r.Status != 200 || r.Body["enabled"] != false {
		t.Fatalf("settings after disabling = %s", r.Raw)
	}
	// A deleted organization's token stops working.
	_, tok3 := e.org(t, "yan@example.com", nil)
	p, _ := e.login(t, "yan@example.com")
	orgs, _ := e.k.ID.Orgs(ctx, p)
	if err := e.k.ID.DeleteOrg(ctx, p, orgs[0].ID, identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	if r := e.idp.Do("GET", "/scim/v2/Users", nil, tok3...); r.Status != 401 {
		t.Fatalf("deleted org's token = %d", r.Status)
	}
}

func TestSettingsAccess(t *testing.T) {
	e := newEnv(t)
	orgID, tok := e.org(t, "ana@example.com", nil)
	e.idp.Do("POST", "/scim/v2/Users", map[string]any{"userName": "bob@example.com"}, tok...)
	e.join(t, "bob@example.com") // viewer
	_, bob := e.login(t, "bob@example.com")
	if r := e.web.Do("GET", "/auth/orgs/"+orgID+"/scim", nil, bob...); r.Status != 403 {
		t.Fatalf("viewer reads settings = %d", r.Status)
	}
	_, eve := e.login(t, "eve@example.com")
	if r := e.web.Do("PUT", "/auth/orgs/"+orgID+"/scim", map[string]any{"default_role": "admin"}, eve...); r.Status != 404 {
		t.Fatalf("stranger configures = %d", r.Status)
	}
	_, ana := e.login(t, "ana@example.com")
	for _, bad := range []map[string]any{{"default_role": "owner"}, {"default_role": "viewer", "group_roles": map[string]string{"x": "owner"}}, {"default_role": "viewer", "group_roles": map[string]string{"a": "admin", "A ": "viewer"}}} {
		if r := e.web.Do("PUT", "/auth/orgs/"+orgID+"/scim", bad, ana...); r.Status != 400 {
			t.Fatalf("configure %v = %d %s", bad, r.Status, r.Raw)
		}
	}
	// An admin (members.* but not owner) cannot map a group to a role it
	// does not cover: it covers admin's own permissions, so this passes,
	// while sudo is still required.
	p, _ := e.login(t, "ana@example.com")
	a, _ := e.k.ID.AccountByEmail(ctx, "bob@example.com")
	if err := e.k.ID.UnassignRole(ctx, a.ID, "viewer", orgID); err != nil {
		t.Fatal(err)
	}
	if err := e.k.ID.AssignRole(ctx, a.ID, "admin", orgID); err != nil {
		t.Fatal(err)
	}
	_ = p
	_, bob = e.login(t, "bob@example.com")
	if r := e.web.Do("PUT", "/auth/orgs/"+orgID+"/scim", map[string]any{"default_role": "developer", "group_roles": map[string]string{"Ops": "admin"}}, bob...); r.Status != 200 {
		t.Fatalf("admin configures = %d %s", r.Status, r.Raw)
	}
	// Changing the default role applies at once.
	if got := e.roles(t, "bob@example.com", orgID); !slices.Equal(got, []string{"developer"}) {
		t.Fatalf("bob after the new default = %v", got)
	}
}

func TestNew(t *testing.T) {
	k := identitytest.New(t, identity.Config{}, identity.WithAuthorizer(authz.MustNew(perms, roles)), identity.WithOrganizations("owner"))
	for _, rank := range [][]string{nil, {"owner"}, {"ghost"}} {
		if _, err := scim.New(k.ID, scim.WithRoles(rank...)); err == nil {
			t.Errorf("roles %v accepted", rank)
		}
	}
	plain := identitytest.New(t, identity.Config{})
	if _, err := scim.New(plain.ID, scim.WithRoles("viewer")); err == nil {
		t.Error("identity without organizations accepted")
	}
}

func TestFilterAndPaths(t *testing.T) {
	for in, want := range map[string]string{`userName eq "a@b.c"`: "userName=a@b.c", `externalId EQ "x\"y"`: `externalId=x"y`, ``: "=", `displayName eq "Eng"`: "displayName=Eng"} {
		a, v, err := scim.ParseFilter(in)
		if err != nil || a+"="+v != want {
			t.Errorf("ParseFilter(%q) = %q %q %v", in, a, v, err)
		}
	}
	for _, bad := range []string{`userName co "a"`, `title eq "x"`, `userName eq "a" and active eq true`} {
		if _, _, err := scim.ParseFilter(bad); !errors.Is(err, scim.ErrBadFilter) {
			t.Errorf("ParseFilter(%q) = %v", bad, err)
		}
	}
	if scim.MemberOfPath(`members[value eq "abc"]`) != "abc" || scim.MemberOfPath("members") != "" {
		t.Error("MemberOfPath")
	}
}

func TestMemoryStore(t *testing.T) {
	scimtest.StoreSuite(t, func(*testing.T) scim.Store { return scim.NewMemoryStore() })
}

func FuzzParseFilter(f *testing.F) {
	for _, s := range []string{`userName eq "a@b.c"`, `externalId eq "x\"y"`, `members[value eq "1"]`, ``, `a eq "`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		attr, _, err := scim.ParseFilter(s)
		if err == nil && attr != "" && !slices.Contains([]string{"userName", "externalId", "displayName", "id"}, attr) {
			t.Fatalf("attribute %q", attr)
		}
		_ = scim.MemberOfPath(s)
	})
}
