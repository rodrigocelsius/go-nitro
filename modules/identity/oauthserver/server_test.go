package oauthserver_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/oauthserver"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/oauthserver/oauthservertest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

var ctx = context.Background()

const pw = "correct horse battery staple 42"

var perms = authz.Define(append(identity.OrgResources(), authz.Resource("posts", "read", "write"))...)

var roles = authz.Roles{
	"owner":  {"orgs.*", "members.*", "api_keys.*", "posts.*"},
	"member": {"posts.read"},
	"reader": {"posts.read"},
	"writer": {"posts.read", "posts.write"},
}

var scopes = map[string]identity.Scope{
	"read":  {Role: "reader", Requires: "posts.read", Description: "Read posts"},
	"write": {Role: "writer", Requires: "posts.write", Description: "Change posts"},
}

type env struct {
	k    *identitytest.Kit
	srv  *oauthserver.Server
	base string
	web  *identitytest.Client
}

func newEnv(t *testing.T, cfg oauthserver.Config) *env {
	t.Helper()
	az := authz.MustNew(perms, roles)
	k := identitytest.New(t, identity.Config{IPRateLimit: -1}, identity.WithAuthorizer(az), identity.WithOrganizations("owner"), identity.WithScopes(scopes))
	if cfg.Issuer == "" {
		cfg.Issuer = "https://api.test"
	}
	srv, err := oauthserver.New(k.ID, cfg, oauthserver.WithClients(oauthserver.Client{ID: "test-cli", Name: "Test CLI", FirstParty: true}))
	if err != nil {
		t.Fatal(err)
	}
	app := nitro.New()
	k.ID.Mount(app, "/auth")
	srv.Mount(app, "/oauth")
	base := identitytest.Serve(t, app)
	web := identitytest.NewClient(t, base)
	web.HTTP.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &env{k: k, srv: srv, base: base, web: web}
}

// user registers addr and returns a bearer header for a fresh session.
func (e *env) user(t *testing.T, addr string) []string {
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
	return []string{"Authorization", "Bearer " + cr.AccessToken}
}

func (e *env) principal(t *testing.T, h []string) *identity.Principal {
	t.Helper()
	p, err := e.k.ID.AuthenticateBearer(ctx, strings.TrimPrefix(h[1], "Bearer "))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type formResp struct {
	Status int
	Body   map[string]any
}

func (e *env) form(t *testing.T, path string, v url.Values) formResp {
	t.Helper()
	resp, err := http.PostForm(e.base+path, v)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := formResp{Status: resp.StatusCode}
	_ = json.Unmarshal(raw, &out.Body)
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("%s: Cache-Control = %q", path, resp.Header.Get("Cache-Control"))
	}
	return out
}

func (r formResp) str(k string) string { s, _ := r.Body[k].(string); return s }

func pkce() (verifier, challenge string) {
	verifier = strings.Repeat("v", 20) + "-abcdefghijklmnopqrstuvwxyz_0123456789"
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestMetadataAndRegistration(t *testing.T) {
	e := newEnv(t, oauthserver.Config{})
	r := e.web.Do("GET", "/.well-known/oauth-authorization-server", nil)
	if r.Status != 200 || r.Str("token_endpoint") != "https://api.test/oauth/token" || r.Str("registration_endpoint") == "" {
		t.Fatalf("metadata = %d %s", r.Status, r.Raw)
	}
	for _, bad := range [][]string{nil, {"javascript:alert(1)"}, {"http://evil.example/cb"}, {"https://x.test/cb#frag"}, {"data:text/html,x"}, {"file:///etc/passwd"}, {"https://user:pw@x.test/cb"}} {
		if r := e.web.Do("POST", "/oauth/register", map[string]any{"client_name": "x", "redirect_uris": bad}); r.Status != 400 {
			t.Errorf("register %v = %d %s", bad, r.Status, r.Raw)
		}
	}
	r = e.web.Do("POST", "/oauth/register", map[string]any{"client_name": "Agent", "redirect_uris": []string{"https://agent.test/cb", "http://127.0.0.1/cb", "cursor://oauth/cb"}})
	if r.Status != 201 || !strings.HasPrefix(r.Str("client_id"), "c_") || r.Str("token_endpoint_auth_method") != "none" {
		t.Fatalf("register = %d %s", r.Status, r.Raw)
	}

	// Per-IP throttle.
	e2 := newEnv(t, oauthserver.Config{RegistrationsPerHour: 2})
	for i := range 3 {
		r := e2.web.Do("POST", "/oauth/register", map[string]any{"redirect_uris": []string{"https://a.test/cb"}})
		if i < 2 && r.Status != 201 || i == 2 && r.Status != 429 {
			t.Fatalf("registration %d = %d", i, r.Status)
		}
	}
	e3 := newEnv(t, oauthserver.Config{DisableRegistration: true})
	if r := e3.web.Do("POST", "/oauth/register", map[string]any{"redirect_uris": []string{"https://a.test/cb"}}); r.Status != 403 {
		t.Fatalf("disabled registration = %d", r.Status)
	}
}

func TestAuthorizationCodeFlow(t *testing.T) {
	e := newEnv(t, oauthserver.Config{})
	owner := e.user(t, "ana@example.com")
	org, err := e.k.ID.CreateOrg(ctx, e.principal(t, owner), "Acme", identity.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	owner = e.user(t, "ana@example.com")
	reg := e.web.Do("POST", "/oauth/register", map[string]any{"client_name": "Agent", "redirect_uris": []string{"http://127.0.0.1/cb"}})
	cid := reg.Str("client_id")
	verifier, challenge := pkce()
	q := url.Values{"response_type": {"code"}, "client_id": {cid}, "redirect_uri": {"http://127.0.0.1:5555/cb"}, "scope": {"read write"},
		"state": {"st8"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}}

	// Unknown client or redirect: an error page, never a redirect.
	for _, bad := range []url.Values{{"client_id": {"nope"}, "redirect_uri": {"http://127.0.0.1/cb"}}, {"client_id": {cid}, "redirect_uri": {"https://evil.test/cb"}}} {
		if r := e.web.Do("GET", "/oauth/authorize?"+bad.Encode(), nil); r.Status != 400 && r.Status != 401 || r.Header.Get("Location") != "" {
			t.Fatalf("authorize %v = %d %s", bad, r.Status, r.Header.Get("Location"))
		}
	}
	// Missing PKCE goes back to the client with an error.
	noPKCE := url.Values{"client_id": {cid}, "redirect_uri": {"http://127.0.0.1/cb"}, "state": {"s"}}
	if r := e.web.Do("GET", "/oauth/authorize?"+noPKCE.Encode(), nil); r.Status != 302 || !strings.Contains(r.Header.Get("Location"), "error=invalid_request") {
		t.Fatalf("no PKCE = %d %s", r.Status, r.Header.Get("Location"))
	}
	r := e.web.Do("GET", "/oauth/authorize?"+q.Encode(), nil)
	if r.Status != 302 || !strings.HasPrefix(r.Header.Get("Location"), "https://app.test/oauth/consent?") {
		t.Fatalf("authorize = %d %s", r.Status, r.Header.Get("Location"))
	}

	// The consent page data.
	r = e.web.Do("GET", "/oauth/consent?"+q.Encode(), nil, owner...)
	if r.Status != 200 {
		t.Fatalf("consent = %d %s", r.Status, r.Raw)
	}
	tenants := r.Body["tenants"].([]any)
	if len(tenants) != 1 || len(tenants[0].(map[string]any)["grantable"].([]any)) != 2 {
		t.Fatalf("consent tenants = %s", r.Raw)
	}
	if r := e.web.Do("GET", "/oauth/consent?"+q.Encode(), nil); r.Status != 401 {
		t.Fatalf("anonymous consent = %d", r.Status)
	}

	approve := func(h []string, tenant string, ok bool) *identitytest.Response {
		return e.web.Do("POST", "/oauth/consent", map[string]any{
			"client_id": cid, "redirect_uri": "http://127.0.0.1:5555/cb", "scope": "read write", "state": "st8",
			"code_challenge": challenge, "code_challenge_method": "S256", "tenant_id": tenant, "approve": ok,
		}, h...)
	}
	if r := approve(owner, org.ID, false); r.Status != 200 || !strings.Contains(r.Str("redirect_to"), "error=access_denied") {
		t.Fatalf("deny = %d %s", r.Status, r.Raw)
	}
	// A member holding only posts.read cannot grant write; a stranger
	// cannot use the organization at all.
	member := e.user(t, "bob@example.com")
	if err := e.k.ID.AssignRole(ctx, e.principal(t, member).AccountID, "member", org.ID); err != nil {
		t.Fatal(err)
	}
	if r := approve(member, org.ID, true); r.Status != 400 || r.Str("error") != "invalid_scope" {
		t.Fatalf("member write = %d %s", r.Status, r.Raw)
	}
	stranger := e.user(t, "eve@example.com")
	if r := approve(stranger, org.ID, true); r.Status != 404 {
		t.Fatalf("stranger = %d %s", r.Status, r.Raw)
	}
	r = approve(owner, org.ID, true)
	loc, _ := url.Parse(r.Str("redirect_to"))
	code := loc.Query().Get("code")
	if r.Status != 200 || code == "" || loc.Query().Get("state") != "st8" {
		t.Fatalf("approve = %d %s", r.Status, r.Raw)
	}

	exchange := func(code, verifier, redirect string) formResp {
		return e.form(t, "/oauth/token", url.Values{"grant_type": {"authorization_code"}, "client_id": {cid}, "code": {code},
			"code_verifier": {verifier}, "redirect_uri": {redirect}})
	}
	if r := exchange(code, strings.Repeat("x", 50), "http://127.0.0.1:5555/cb"); r.str("error") != "invalid_grant" {
		t.Fatalf("wrong verifier = %v", r.Body)
	}
	// A failed exchange burns the code (one attempt).
	if r := exchange(code, verifier, "http://127.0.0.1:5555/cb"); r.str("error") != "invalid_grant" {
		t.Fatalf("code after a failed attempt = %v", r.Body)
	}
	r = approve(owner, org.ID, true)
	loc, _ = url.Parse(r.Str("redirect_to"))
	code = loc.Query().Get("code")
	if r := exchange(code, verifier, "http://127.0.0.1:6666/cb"); r.str("error") != "invalid_grant" {
		t.Fatalf("another redirect = %v", r.Body)
	}
	r = approve(owner, org.ID, true)
	loc, _ = url.Parse(r.Str("redirect_to"))
	code = loc.Query().Get("code")
	tok := exchange(code, verifier, "http://127.0.0.1:5555/cb")
	if tok.Status != 200 || tok.str("access_token") == "" || tok.str("refresh_token") == "" || tok.str("scope") != "read write" || tok.str("token_type") != "Bearer" {
		t.Fatalf("token = %d %v", tok.Status, tok.Body)
	}
	if r := exchange(code, verifier, "http://127.0.0.1:5555/cb"); r.str("error") != "invalid_grant" {
		t.Fatalf("code reuse = %v", r.Body)
	}

	// The token acts with the scopes' roles in the organization only.
	p, err := e.k.ID.AuthenticateBearer(ctx, tok.str("access_token"))
	if err != nil || p.ClientID != cid || p.TenantID != org.ID || !slices.Equal(p.Roles, []string{"reader", "writer"}) {
		t.Fatalf("principal = %+v, %v", p, err)
	}
	// A delegated token cannot approve other clients or list grants.
	bearer := []string{"Authorization", "Bearer " + tok.str("access_token")}
	if r := e.web.Do("GET", "/oauth/grants", nil, bearer...); r.Status != 403 {
		t.Fatalf("grants with a delegated token = %d", r.Status)
	}

	// Refresh rotates; replaying the old refresh token ends the grant.
	ref := e.form(t, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {cid}, "refresh_token": {tok.str("refresh_token")}})
	if ref.Status != 200 || ref.str("refresh_token") == tok.str("refresh_token") {
		t.Fatalf("refresh = %d %v", ref.Status, ref.Body)
	}
	if r := e.form(t, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {"test-cli"}, "refresh_token": {ref.str("refresh_token")}}); r.str("error") != "invalid_grant" {
		t.Fatalf("refresh by another client = %v", r.Body)
	}

	// The person sees and revokes the grant.
	r = e.web.Do("GET", "/oauth/grants", nil, owner...)
	grants := r.Body["grants"].([]any)
	if r.Status != 200 || len(grants) != 1 || grants[0].(map[string]any)["client_name"] != "Agent" {
		t.Fatalf("grants = %d %s", r.Status, r.Raw)
	}
	gid := grants[0].(map[string]any)["id"].(string)
	if r := e.web.Do("DELETE", "/oauth/grants/"+gid, nil, member...); r.Status != 404 {
		t.Fatalf("revoke another's grant = %d", r.Status)
	}
	if r := e.web.Do("DELETE", "/oauth/grants/"+gid, nil, owner...); r.Status != 204 {
		t.Fatalf("revoke grant = %d %s", r.Status, r.Raw)
	}
	if _, err := e.k.ID.AuthenticateBearer(ctx, ref.str("access_token")); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("after revoking the grant = %v", err)
	}
	if r := e.form(t, "/oauth/token", url.Values{"grant_type": {"password"}, "client_id": {cid}}); r.str("error") != "unsupported_grant_type" {
		t.Fatalf("password grant = %v", r.Body)
	}
}

func TestRevocationEndpoint(t *testing.T) {
	e := newEnv(t, oauthserver.Config{})
	h := e.user(t, "ana@example.com")
	ds := e.form(t, "/oauth/device_authorization", url.Values{"client_id": {"test-cli"}, "device_name": {"laptop"}})
	if err := e.srv.AnswerDevice(ctx, e.principal(t, h), ds.str("user_code"), true, ""); err != nil {
		t.Fatal(err)
	}
	tok := e.form(t, "/oauth/token", url.Values{"grant_type": {oauthserver.GrantDeviceCode}, "client_id": {"test-cli"}, "device_code": {ds.str("device_code")}})
	if tok.Status != 200 {
		t.Fatalf("device token = %d %v", tok.Status, tok.Body)
	}
	if r := e.form(t, "/oauth/revoke", url.Values{"client_id": {"test-cli"}, "token": {"garbage"}}); r.Status != 200 {
		t.Fatalf("revoke garbage = %d", r.Status)
	}
	if r := e.form(t, "/oauth/revoke", url.Values{"client_id": {"test-cli"}, "token": {tok.str("refresh_token")}}); r.Status != 200 {
		t.Fatalf("revoke = %d", r.Status)
	}
	if _, err := e.k.ID.AuthenticateBearer(ctx, tok.str("access_token")); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("after revoke = %v", err)
	}
}

func TestDeviceFlowFirstParty(t *testing.T) {
	e := newEnv(t, oauthserver.Config{DeviceInterval: time.Second})
	h := e.user(t, "ana@example.com")
	ds := e.form(t, "/oauth/device_authorization", url.Values{"client_id": {"test-cli"}, "device_name": {"ana's laptop"}})
	if ds.Status != 200 || len(ds.str("user_code")) != 9 || !strings.Contains(ds.str("verification_uri_complete"), "code=") {
		t.Fatalf("device start = %d %v", ds.Status, ds.Body)
	}
	poll := func() formResp {
		return e.form(t, "/oauth/token", url.Values{"grant_type": {oauthserver.GrantDeviceCode}, "client_id": {"test-cli"}, "device_code": {ds.str("device_code")}})
	}
	if r := poll(); r.str("error") != "authorization_pending" {
		t.Fatalf("first poll = %v", r.Body)
	}
	if r := poll(); r.str("error") != "slow_down" {
		t.Fatalf("fast poll = %v", r.Body)
	}
	// The page accepts what a person types.
	typed := strings.ToLower(strings.ReplaceAll(ds.str("user_code"), "-", " "))
	r := e.web.Do("GET", "/oauth/device?user_code="+url.QueryEscape(typed), nil, h...)
	if r.Status != 200 || r.Str("device_name") != "ana's laptop" || r.Body["first_party"] != true {
		t.Fatalf("device info = %d %s", r.Status, r.Raw)
	}
	if r := e.web.Do("POST", "/oauth/device", map[string]any{"user_code": typed, "approve": true}, h...); r.Status != 204 {
		t.Fatalf("approve = %d %s", r.Status, r.Raw)
	}
	if r := e.web.Do("POST", "/oauth/device", map[string]any{"user_code": typed, "approve": true}, h...); r.Status != 404 {
		t.Fatalf("approve twice = %d", r.Status)
	}
	e.k.Clock.Advance(2 * time.Second)
	tok := poll()
	if tok.Status != 200 || tok.str("access_token") == "" {
		t.Fatalf("token = %d %v", tok.Status, tok.Body)
	}
	p, err := e.k.ID.AuthenticateBearer(ctx, tok.str("access_token"))
	if err != nil || p.ClientID != "" || p.AccountID != e.principal(t, h).AccountID {
		t.Fatalf("CLI principal = %+v, %v", p, err)
	}
	if r := poll(); r.str("error") != "expired_token" {
		t.Fatalf("poll after use = %v", r.Body)
	}
	// First-party refresh tokens refresh through the token endpoint.
	if r := e.form(t, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {"test-cli"}, "refresh_token": {tok.str("refresh_token")}}); r.Status != 200 {
		t.Fatalf("CLI refresh = %d %v", r.Status, r.Body)
	}

	// Denied and expired authorizations.
	ds2 := e.form(t, "/oauth/device_authorization", url.Values{"client_id": {"test-cli"}})
	if err := e.srv.AnswerDevice(ctx, e.principal(t, h), ds2.str("user_code"), false, ""); err != nil {
		t.Fatal(err)
	}
	if r := e.form(t, "/oauth/token", url.Values{"grant_type": {oauthserver.GrantDeviceCode}, "client_id": {"test-cli"}, "device_code": {ds2.str("device_code")}}); r.str("error") != "access_denied" {
		t.Fatalf("denied = %v", r.Body)
	}
	ds3 := e.form(t, "/oauth/device_authorization", url.Values{"client_id": {"test-cli"}})
	e.k.Clock.Advance(11 * time.Minute)
	if err := e.srv.AnswerDevice(ctx, e.principal(t, e.user(t, "ana@example.com")), ds3.str("user_code"), true, ""); !errors.Is(err, oauthserver.ErrUnknownUserCode) {
		t.Fatalf("approve expired = %v", err)
	}
	if r := e.form(t, "/oauth/device_authorization", url.Values{"client_id": {"ghost"}}); r.Status != 401 {
		t.Fatalf("unknown client = %d", r.Status)
	}
	e.k.Clock.Advance(2 * time.Hour)
	if n, err := e.srv.Cleanup(ctx); err != nil || n == 0 {
		t.Fatalf("cleanup = %d, %v", n, err)
	}
}

func TestDeviceFlowThirdParty(t *testing.T) {
	e := newEnv(t, oauthserver.Config{})
	h := e.user(t, "ana@example.com")
	org, err := e.k.ID.CreateOrg(ctx, e.principal(t, h), "Acme", identity.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	h = e.user(t, "ana@example.com")
	reg := e.web.Do("POST", "/oauth/register", map[string]any{"client_name": "TV app", "redirect_uris": []string{"https://tv.test/cb"}})
	cid := reg.Str("client_id")
	if r := e.form(t, "/oauth/device_authorization", url.Values{"client_id": {cid}, "scope": {"admin"}}); r.str("error") != "invalid_scope" {
		t.Fatalf("unknown scope = %v", r.Body)
	}
	ds := e.form(t, "/oauth/device_authorization", url.Values{"client_id": {cid}, "scope": {"read"}})
	if err := e.srv.AnswerDevice(ctx, e.principal(t, h), ds.str("user_code"), true, ""); !errors.Is(err, oauthserver.ErrInvalidRequest) {
		t.Fatalf("third party without a tenant = %v", err)
	}
	if err := e.srv.AnswerDevice(ctx, e.principal(t, h), ds.str("user_code"), true, org.ID); err != nil {
		t.Fatal(err)
	}
	tok := e.form(t, "/oauth/token", url.Values{"grant_type": {oauthserver.GrantDeviceCode}, "client_id": {cid}, "device_code": {ds.str("device_code")}})
	p, err := e.k.ID.AuthenticateBearer(ctx, tok.str("access_token"))
	if err != nil || p.ClientID != cid || !slices.Equal(p.Roles, []string{"reader"}) || p.TenantID != org.ID {
		t.Fatalf("TV principal = %+v, %v", p, err)
	}
	// Another client cannot redeem the device code.
	ds2 := e.form(t, "/oauth/device_authorization", url.Values{"client_id": {cid}, "scope": {"read"}})
	_ = e.srv.AnswerDevice(ctx, e.principal(t, h), ds2.str("user_code"), true, org.ID)
	if r := e.form(t, "/oauth/token", url.Values{"grant_type": {oauthserver.GrantDeviceCode}, "client_id": {"test-cli"}, "device_code": {ds2.str("device_code")}}); r.str("error") != "expired_token" {
		t.Fatalf("device code by another client = %v", r.Body)
	}
}

func TestNewValidation(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	if _, err := oauthserver.New(k.ID, oauthserver.Config{}); err == nil {
		t.Fatal("no issuer accepted")
	}
	if _, err := oauthserver.New(k.ID, oauthserver.Config{Issuer: "https://a.test"}); err == nil {
		t.Fatal("registration without scopes accepted")
	}
	if _, err := oauthserver.New(k.ID, oauthserver.Config{Issuer: "https://a.test", DisableRegistration: true},
		oauthserver.WithClients(oauthserver.Client{ID: "cli", FirstParty: true})); err != nil {
		t.Fatalf("first-party only = %v", err)
	}
	if _, err := oauthserver.New(k.ID, oauthserver.Config{Issuer: "https://a.test", DisableRegistration: true},
		oauthserver.WithClients(oauthserver.Client{ID: "x", FirstParty: true, RedirectURIs: []string{"javascript:x"}})); err == nil {
		t.Fatal("bad static redirect accepted")
	}
}

func TestNormalizeUserCode(t *testing.T) {
	for in, want := range map[string]string{"wdjb-mjht": "WDJB-MJHT", "WDJB MJHT": "WDJB-MJHT", "wdjbmjht": "WDJB-MJHT", "WDJB": "", "AEIOUAEI": "", strings.Repeat("B", 40): ""} {
		if got := oauthserver.NormalizeUserCode(in); got != want {
			t.Errorf("NormalizeUserCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMemoryStore(t *testing.T) {
	oauthservertest.StoreSuite(t, func(*testing.T) oauthserver.Store { return oauthserver.NewMemoryStore() })
}
