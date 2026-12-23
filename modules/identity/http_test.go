package identity_test

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

type server struct {
	k   *identitytest.Kit
	app *nitro.App
	url string
}

func newServer(t *testing.T, cfg identity.Config, appCfg ...nitro.Config) *server {
	t.Helper()
	k := identitytest.New(t, cfg)
	ac := nitro.Config{DisableTelemetry: true}
	if len(appCfg) > 0 {
		ac = appCfg[0]
		ac.DisableTelemetry = true
	}
	app := nitro.New(ac)
	k.ID.Mount(app, "/auth")
	api := app.Group("/api", k.ID.Middleware())
	api.Get("/whoami", func(c *nitro.Ctx) error {
		claims, err := c.Claims()
		if err != nil {
			return err
		}
		return c.OK(nitro.Map{"user_id": c.UserID(), "email": claims.Email, "tenant": c.TenantID()})
	})
	api.Get("/admin", func(c *nitro.Ctx) error { return c.OK(nitro.Map{"ok": true}) }, nitro.RequireRole("admin"))
	api.Post("/sensitive", func(c *nitro.Ctx) error { return c.OK(nitro.Map{"ok": true}) }, k.ID.RequireSudo())
	app.Get("/public", func(c *nitro.Ctx) error {
		if p := identity.PrincipalFrom(c); p != nil {
			return c.OK(nitro.Map{"who": p.Email})
		}
		return c.OK(nitro.Map{"who": "anonymous"})
	}, k.ID.Optional())
	return &server{k: k, app: app, url: identitytest.Serve(t, app)}
}

// signUp registers and verifies addr through the API.
func (s *server) signUp(t *testing.T, c *identitytest.Client, addr string) {
	t.Helper()
	r := c.Do("POST", "/auth/register", map[string]any{"email": addr, "password": pw, "name": "Ana"})
	if r.Status != 202 {
		t.Fatalf("register: %d %s", r.Status, r.Raw)
	}
	s.k.ID.Flush()
	r = c.Do("POST", "/auth/verify-email", map[string]any{"token": s.k.Mailer.Token(addr, identity.MailVerifyEmail)})
	if r.Status != 200 {
		t.Fatalf("verify: %d %s", r.Status, r.Raw)
	}
}

func TestHTTPCookieFlow(t *testing.T) {
	s := newServer(t, identity.Config{Development: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")

	// Browsers (Sec-Fetch-Site) get the cookie.
	c.Headers["Sec-Fetch-Site"] = "same-origin"
	r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw})
	if r.Status != 200 || r.Body["access_token"] != nil || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("login: %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/api/whoami", nil)
	if r.Status != 200 || r.Str("email") != "ana@example.com" || r.Str("user_id") == "" {
		t.Fatalf("whoami: %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/auth/me", nil)
	acc, _ := r.Body["account"].(map[string]any)
	if r.Status != 200 || acc["email"] != "ana@example.com" || acc["email_verified"] != true {
		t.Fatalf("me: %d %s", r.Status, r.Raw)
	}
	r = c.Do("PATCH", "/auth/me", map[string]any{"name": "Ana Maria"})
	if acc, _ := r.Body["account"].(map[string]any); r.Status != 200 || acc["name"] != "Ana Maria" {
		t.Fatalf("patch me: %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/auth/sessions", nil)
	if list, _ := r.Body["sessions"].([]any); r.Status != 200 || len(list) != 1 || list[0].(map[string]any)["current"] != true {
		t.Fatalf("sessions: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("GET", "/public", nil); r.Str("who") != "ana@example.com" {
		t.Fatalf("optional: %s", r.Raw)
	}

	r = c.Do("POST", "/auth/logout", nil)
	if r.Status != 204 {
		t.Fatalf("logout: %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/api/whoami", nil)
	if r.Status != 401 || r.Code() != "UNAUTHENTICATED" {
		t.Fatalf("after logout: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("GET", "/public", nil); r.Str("who") != "anonymous" {
		t.Fatalf("optional anonymous: %s", r.Raw)
	}
}

func TestHTTPTokenFlow(t *testing.T) {
	s := newServer(t, identity.Config{Development: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")

	r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw})
	if r.Status != 200 || r.Str("token_type") != "Bearer" || r.Body["expires_in"] != float64(900) {
		t.Fatalf("login: %d %s", r.Status, r.Raw)
	}
	access, refresh := r.Str("access_token"), r.Str("refresh_token")
	if len(r.Header.Values("Set-Cookie")) != 0 {
		t.Fatal("token login set a cookie")
	}
	r = c.Do("GET", "/api/whoami", nil, "Authorization", "Bearer "+access)
	if r.Status != 200 {
		t.Fatalf("whoami: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/auth/refresh", map[string]any{"refresh_token": refresh})
	if r.Status != 200 || r.Str("refresh_token") == refresh {
		t.Fatalf("refresh: %d %s", r.Status, r.Raw)
	}
	access2 := r.Str("access_token")
	r = c.Do("POST", "/auth/logout", nil, "Authorization", "Bearer "+access2)
	if r.Status != 204 {
		t.Fatalf("logout: %d %s", r.Status, r.Raw)
	}
	// Logout invalidates the bearer token at once (not at expiry).
	for _, tok := range []string{access, access2} {
		r = c.Do("GET", "/api/whoami", nil, "Authorization", "Bearer "+tok)
		if r.Status != 401 || r.Code() != "SESSION_REVOKED" {
			t.Fatalf("bearer after logout: %d %s", r.Status, r.Raw)
		}
	}
	r = c.Do("GET", "/api/whoami", nil, "Authorization", "Bearer garbage")
	if r.Status != 401 || r.Code() != "UNAUTHENTICATED" {
		t.Fatalf("garbage bearer: %d %s", r.Status, r.Raw)
	}
	r = c.Do("GET", "/public", nil, "Authorization", "Bearer garbage")
	if r.Status != 401 {
		t.Fatalf("optional with invalid bearer: %d", r.Status)
	}
}

func TestHTTPProductionCookieAttributes(t *testing.T) {
	s := newServer(t, identity.Config{})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "remember": true}, "Sec-Fetch-Site", "same-origin")
	if r.Status != 200 {
		t.Fatalf("login: %d %s", r.Status, r.Raw)
	}
	sc := r.Header.Get("Set-Cookie")
	for _, want := range []string{"__Host-nitro_session=", "secure", "httponly", "samesite=lax", "path=/", "max-age="} {
		if !strings.Contains(strings.ToLower(sc), strings.ToLower(want)) {
			t.Errorf("Set-Cookie %q lacks %q", sc, want)
		}
	}
	if strings.Contains(strings.ToLower(sc), "domain=") {
		t.Errorf("__Host- cookie must not carry Domain: %q", sc)
	}
}

func TestHTTPCrossOriginProtection(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, TrustedOrigins: []string{"https://app.example.com"}})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")

	// A cross-site page cannot sign the browser in (login CSRF) …
	r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw}, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example")
	if r.Status != 403 || r.Code() != "CROSS_ORIGIN_REJECTED" {
		t.Fatalf("cross-site login: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw}, "Sec-Fetch-Site", "same-origin")
	if r.Status != 200 {
		t.Fatalf("login: %d", r.Status)
	}
	// … nor make it write with its cookie.
	r = c.Do("POST", "/auth/logout-all", nil, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example")
	if r.Status != 403 || r.Code() != "CROSS_ORIGIN_REJECTED" {
		t.Fatalf("cross-site write: %d %s", r.Status, r.Raw)
	}
	// Old browsers without Sec-Fetch-Site: a foreign Origin is refused too.
	r = c.Do("PATCH", "/auth/me", map[string]any{"name": "x"}, "Origin", "https://evil.example")
	if r.Status != 403 {
		t.Fatalf("foreign origin write: %d %s", r.Status, r.Raw)
	}
	// Reads and trusted origins pass.
	if r = c.Do("GET", "/auth/me", nil, "Sec-Fetch-Site", "cross-site"); r.Status != 200 {
		t.Fatalf("cross-site read: %d", r.Status)
	}
	r = c.Do("PATCH", "/auth/me", map[string]any{"name": "ok"}, "Sec-Fetch-Site", "same-site", "Origin", "https://app.example.com")
	if r.Status != 200 {
		t.Fatalf("trusted origin write: %d %s", r.Status, r.Raw)
	}
}

func TestHTTPRateLimitRetryAfter(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, IPRateLimit: 3})
	c := identitytest.NewClient(t, s.url)
	var r *identitytest.Response
	for range 4 {
		r = c.Do("POST", "/auth/password/forgot", map[string]any{"email": "a@x.com"})
	}
	if r.Status != 429 || r.Code() != "TOO_MANY_ATTEMPTS" || r.Header.Get("Retry-After") != "60" {
		t.Fatalf("4th request: %d %s Retry-After=%q", r.Status, r.Raw, r.Header.Get("Retry-After"))
	}
}

func TestHTTPAccountThrottleRetryAfter(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, LoginMaxFailures: 2, IPRateLimit: -1})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	for range 2 {
		c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": "wrong password here"})
	}
	r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw})
	if r.Status != 429 || r.Header.Get("Retry-After") == "" {
		t.Fatalf("throttled login: %d %s", r.Status, r.Raw)
	}
}

func TestHTTPNoEnumeration(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, IPRateLimit: -1})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	same := func(name string, a, b *identitytest.Response) {
		t.Helper()
		if a.Status != b.Status || !bytes.Equal(a.Raw, b.Raw) {
			t.Errorf("%s differs: %d %s vs %d %s", name, a.Status, a.Raw, b.Status, b.Raw)
		}
	}
	reg := func(addr string) *identitytest.Response {
		return c.Do("POST", "/auth/register", map[string]any{"email": addr, "password": pw})
	}
	same("register", reg("ana@example.com"), reg("new@example.com"))
	forgot := func(addr string) *identitytest.Response {
		return c.Do("POST", "/auth/password/forgot", map[string]any{"email": addr})
	}
	same("forgot", forgot("ana@example.com"), forgot("nobody@example.com"))
	resend := func(addr string) *identitytest.Response {
		return c.Do("POST", "/auth/verify-email/resend", map[string]any{"email": addr})
	}
	same("resend", resend("ana@example.com"), resend("nobody@example.com"))
	login := func(addr, p string) *identitytest.Response {
		return c.Do("POST", "/auth/login", map[string]any{"email": addr, "password": p})
	}
	a, b := login("nobody@example.com", pw), login("ana@example.com", "wrong password here")
	same("login", a, b)
	if a.Status != 401 || a.Code() != "INVALID_CREDENTIALS" {
		t.Fatalf("login failure: %d %s", a.Status, a.Raw)
	}
}

func TestHTTPProblemDetails(t *testing.T) {
	s := newServer(t, identity.Config{Development: true}, nitro.Config{ErrorHandler: nitro.ProblemDetails()})
	c := identitytest.NewClient(t, s.url)
	r := c.Do("POST", "/auth/login", map[string]any{"email": "a@x.com", "password": pw})
	if r.Status != 401 || r.Header.Get("Content-Type") != "application/problem+json" || r.Code() != "INVALID_CREDENTIALS" || r.Body["status"] != float64(401) {
		t.Fatalf("problem: %d %s %s", r.Status, r.Header.Get("Content-Type"), r.Raw)
	}
	r = c.Do("POST", "/auth/register", map[string]any{"email": "a@x.com", "password": "short"})
	if r.Status != 422 || r.Code() != "WEAK_PASSWORD" {
		t.Fatalf("weak: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/auth/verify-email", map[string]any{"token": "nope"})
	if r.Status != 400 || r.Code() != "TOKEN_INVALID" {
		t.Fatalf("token: %d %s", r.Status, r.Raw)
	}
}

func TestHTTPRequireRoleCompat(t *testing.T) {
	s := newServer(t, identity.Config{Development: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	login := func() string {
		return c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw}).Str("access_token")
	}
	tok := login()
	if r := c.Do("GET", "/api/admin", nil, "Authorization", "Bearer "+tok); r.Status != 403 {
		t.Fatalf("non-admin: %d %s", r.Status, r.Raw)
	}
	a, _ := s.k.ID.AccountByEmail(ctx, "ana@example.com")
	_ = s.k.Store.AssignRole(ctx, a.ID, "admin", "")
	tok = login()
	if r := c.Do("GET", "/api/admin", nil, "Authorization", "Bearer "+tok); r.Status != 200 {
		t.Fatalf("admin: %d %s", r.Status, r.Raw)
	}
}

func TestHTTPSudoAndSessions(t *testing.T) {
	s := newServer(t, identity.Config{Development: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	login := func() *identitytest.Response {
		return c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"})
	}
	first, second := login(), login()
	auth := func(r *identitytest.Response) []string {
		return []string{"Authorization", "Bearer " + r.Str("access_token")}
	}
	if r := c.Do("POST", "/api/sensitive", nil, auth(first)...); r.Status != 200 {
		t.Fatalf("sensitive right after login: %d %s", r.Status, r.Raw)
	}
	s.k.Clock.Advance(11 * time.Minute)
	if r := c.Do("POST", "/api/sensitive", nil, auth(first)...); r.Status != 403 || r.Code() != "REAUTH_REQUIRED" {
		t.Fatalf("sensitive without sudo: %d %s", r.Status, r.Raw)
	}
	r := c.Do("POST", "/auth/email/change", map[string]any{"email": "new@example.com"}, auth(first)...)
	if r.Status != 403 || r.Code() != "REAUTH_REQUIRED" {
		t.Fatalf("change without sudo: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/auth/confirm-password", map[string]any{"password": pw}, auth(first)...)
	if r.Status != 200 || r.Str("sudo_until") == "" {
		t.Fatalf("confirm: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/api/sensitive", nil, auth(first)...); r.Status != 200 {
		t.Fatalf("sensitive in sudo: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/auth/email/change", map[string]any{"email": "new@example.com"}, auth(first)...)
	if r.Status != 202 {
		t.Fatalf("change: %d %s", r.Status, r.Raw)
	}
	sess, _ := second.Body["session"].(map[string]any)
	r = c.Do("DELETE", "/auth/sessions/"+sess["id"].(string), nil, auth(first)...)
	if r.Status != 204 {
		t.Fatalf("revoke: %d %s", r.Status, r.Raw)
	}
	if r = c.Do("GET", "/auth/me", nil, auth(second)...); r.Status != 401 {
		t.Fatalf("revoked session: %d", r.Status)
	}
	r = c.Do("POST", "/auth/password/change", map[string]any{"current_password": pw, "new_password": "a brand new passphrase"}, auth(first)...)
	if r.Status != 200 || r.Str("access_token") == "" {
		t.Fatalf("password change: %d %s", r.Status, r.Raw)
	}
	if r2 := c.Do("GET", "/auth/me", nil, auth(first)...); r2.Status != 401 {
		t.Fatalf("pre-change token: %d", r2.Status)
	}
	if r2 := c.Do("GET", "/auth/me", nil, auth(r)...); r2.Status != 200 {
		t.Fatalf("renewed token: %d %s", r2.Status, r2.Raw)
	}
	r = c.Do("DELETE", "/auth/me", map[string]any{"email": "ana@example.com"}, auth(r)...)
	if r.Status != 204 {
		t.Fatalf("delete: %d %s", r.Status, r.Raw)
	}
}

func TestHTTPJWKSAndRemoteVerifier(t *testing.T) {
	s := newServer(t, identity.Config{Development: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	tok := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw}).Str("access_token")

	doc, err := identity.FetchJWKS(ctx, s.url+"/.well-known/jwks.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := identity.NewVerifier(identity.VerifierConfig{JWKS: doc, Now: s.k.Clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	// Another service protects its routes with nitro.JWTMiddleware.
	other := nitro.New(nitro.Config{DisableTelemetry: true})
	other.Get("/orders", func(c *nitro.Ctx) error { return c.OK(nitro.Map{"user": c.UserID()}) }, nitro.JWTMiddleware(v))
	oc := identitytest.NewClient(t, identitytest.Serve(t, other))
	if r := oc.Do("GET", "/orders", nil, "Authorization", "Bearer "+tok); r.Status != 200 || r.Str("user") == "" {
		t.Fatalf("remote verify: %d %s", r.Status, r.Raw)
	}
	if r := oc.Do("GET", "/orders", nil); r.Status != 401 {
		t.Fatalf("remote without token: %d", r.Status)
	}
}

func TestHTTPMalformedBody(t *testing.T) {
	s := newServer(t, identity.Config{Development: true})
	req, _ := http.NewRequest("POST", s.url+"/auth/login", strings.NewReader("{not json"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 422 {
		t.Fatalf("malformed body: %d", resp.StatusCode)
	}
}

func TestHTTPActivity(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, Audit: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	s.signUp(t, c, "bob@example.com")
	if r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": "wrong password!!", "mode": "token"}); r.Status != 401 {
		t.Fatalf("bad login: %d", r.Status)
	}
	s.k.Clock.Advance(time.Second)
	r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"}, "User-Agent", "activity-test")
	ana := []string{"Authorization", "Bearer " + r.Str("access_token")}

	if r := c.Do("GET", "/auth/me/activity", nil); r.Status != 401 {
		t.Fatalf("anonymous: %d", r.Status)
	}
	r = c.Do("GET", "/auth/me/activity?limit=2", nil, ana...)
	events, _ := r.Body["events"].([]any)
	if r.Status != 200 || len(events) != 2 {
		t.Fatalf("activity: %d %s", r.Status, r.Raw)
	}
	first := events[0].(map[string]any)
	if first["type"] != string(identity.EventLoginSucceeded) || first["user_agent"] != "activity-test" || first["session_id"] == nil {
		t.Fatalf("newest event: %v", first)
	}
	if second := events[1].(map[string]any); second["type"] != string(identity.EventLoginFailed) {
		t.Fatalf("second event: %v", second)
	}
	r = c.Do("GET", "/auth/me/activity", nil, ana...)
	if !strings.Contains(string(r.Raw), `"type":"registered"`) {
		t.Fatalf("registration missing: %s", r.Raw)
	}
}

func TestHTTPActivityIsPerAccount(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, Audit: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	s.signUp(t, c, "bob@example.com")
	r := c.Do("POST", "/auth/login", map[string]any{"email": "bob@example.com", "password": pw, "mode": "token"})
	r = c.Do("GET", "/auth/me/activity", nil, "Authorization", "Bearer "+r.Str("access_token"))
	events := r.Body["events"].([]any)
	if len(events) != 3 { // registered, email_verified, login_succeeded
		t.Fatalf("bob sees %d events: %s", len(events), r.Raw)
	}
	if strings.Contains(string(r.Raw), "ana@example.com") {
		t.Fatal("another account's activity leaked")
	}
}
