package identity_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/identity/v2"
	"github.com/rodrigocelsius/go-nitro/identity/v2/identitytest"
	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
)

type fakeUser struct {
	ID       string
	Email    string
	Verified bool
	Name     string
}

// fakeOAuth is an authorization server for "google" (/g) and "github" (/gh)
// that checks PKCE at the token endpoint.
type fakeOAuth struct {
	t     *testing.T
	srv   *httptest.Server
	mu    sync.Mutex
	codes map[string]fakeGrant // code → grant
	toks  map[string]fakeUser  // access token → user
	n     int
}

type fakeGrant struct {
	user      fakeUser
	challenge string
}

func newFakeOAuth(t *testing.T) *fakeOAuth {
	f := &fakeOAuth{t: t, codes: map[string]fakeGrant{}, toks: map[string]fakeUser{}}
	mux := http.NewServeMux()
	token := func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		g, ok := f.codes[r.PostForm.Get("code")]
		delete(f.codes, r.PostForm.Get("code"))
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			f.mu.Unlock()
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		f.n++
		at := "at-" + strconv.Itoa(f.n)
		f.toks[at] = g.user
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600}`, at)
	}
	user := func(r *http.Request) (fakeUser, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		u, ok := f.toks[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		return u, ok
	}
	mux.HandleFunc("POST /g/token", token)
	mux.HandleFunc("POST /gh/token", token)
	mux.HandleFunc("GET /g/userinfo", func(w http.ResponseWriter, r *http.Request) {
		u, ok := user(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": u.ID, "email": u.Email, "verified_email": u.Verified, "name": u.Name})
	})
	mux.HandleFunc("GET /gh/user", func(w http.ResponseWriter, r *http.Request) {
		u, ok := user(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		n, _ := strconv.Atoi(u.ID)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": n, "login": "gh", "name": u.Name, "email": u.Email})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOAuth) providers() []nitro.OAuthProvider {
	cfg := func(p string) nitro.OAuthConfig {
		return nitro.OAuthConfig{ClientID: "cid", ClientSecret: "cs", RedirectURL: "http://api.test/auth/oauth/x/callback",
			Endpoints: nitro.OAuthEndpoints{AuthURL: f.srv.URL + p + "/authorize", TokenURL: f.srv.URL + p + "/token", UserInfoURL: f.srv.URL + p + userPath(p)}}
	}
	return []nitro.OAuthProvider{nitro.GoogleOAuth(cfg("/g")), nitro.GitHubOAuth(cfg("/gh"))}
}

func userPath(p string) string {
	if p == "/gh" {
		return "/user"
	}
	return "/userinfo"
}

// approve plays the user consenting at the provider: it reads the
// authorization URL and returns the callback query.
func (f *fakeOAuth) approve(authURL string, u fakeUser) url.Values {
	f.t.Helper()
	p, err := url.Parse(authURL)
	if err != nil || !strings.HasPrefix(authURL, f.srv.URL) {
		f.t.Fatalf("authorization URL %q", authURL)
	}
	q := p.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		f.t.Fatalf("no PKCE/state in %q", authURL)
	}
	f.mu.Lock()
	f.n++
	code := "code-" + strconv.Itoa(f.n)
	f.codes[code] = fakeGrant{user: u, challenge: q.Get("code_challenge")}
	f.mu.Unlock()
	return url.Values{"code": {code}, "state": {q.Get("state")}}
}

type oauthEnv struct {
	*server
	f *fakeOAuth
}

func newOAuthServer(t *testing.T, cfg identity.Config) *oauthEnv {
	t.Helper()
	f := newFakeOAuth(t)
	cfg.Development = true
	k := identitytest.New(t, cfg, identity.WithOAuth(f.providers()...))
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.ID.Mount(app, "/auth")
	return &oauthEnv{server: &server{k: k, app: app, url: identitytest.Serve(t, app)}, f: f}
}

// get sends a request without following redirects (cookies kept).
func get(t *testing.T, c *identitytest.Client, method, path string, header ...string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, c.Base+path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	hc := &http.Client{Jar: c.HTTP.Jar, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

// signIn runs start → consent → callback and returns the final Location.
func (e *oauthEnv) signIn(t *testing.T, c *identitytest.Client, provider, query string, u fakeUser) string {
	t.Helper()
	r := get(t, c, "GET", "/auth/oauth/"+provider+query)
	if r.StatusCode != 302 {
		t.Fatalf("start: %d", r.StatusCode)
	}
	cb := e.f.approve(r.Header.Get("Location"), u)
	return e.callback(t, c, provider, cb)
}

func (e *oauthEnv) callback(t *testing.T, c *identitytest.Client, provider string, q url.Values) string {
	t.Helper()
	r := get(t, c, "GET", "/auth/oauth/"+provider+"/callback?"+q.Encode())
	if r.StatusCode != 303 || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("callback: %d %v", r.StatusCode, r.Header)
	}
	return r.Header.Get("Location")
}

var ana = fakeUser{ID: "g-ana", Email: "Ana@Example.com", Verified: true, Name: "Ana"}

func TestOAuthSignUpAndSignIn(t *testing.T) {
	e := newOAuthServer(t, identity.Config{})
	c := identitytest.NewClient(t, e.url)
	if loc := e.signIn(t, c, "google", "", ana); loc != "https://app.test/" {
		t.Fatalf("landing: %q", loc)
	}
	r := c.Do("GET", "/auth/me", nil)
	if r.Status != 200 || !strings.Contains(string(r.Raw), `"email":"ana@example.com"`) || !strings.Contains(string(r.Raw), `"amr":["fed"]`) {
		t.Fatalf("me: %d %s", r.Status, r.Raw)
	}
	a, err := e.k.Store.AccountByEmail(t.Context(), "ana@example.com")
	if err != nil || !a.EmailVerified() || a.PasswordHash != "" || a.Name != "Ana" {
		t.Fatalf("account: %+v %v", a, err)
	}
	r = c.Do("GET", "/auth/identities", nil)
	if r.Status != 200 || !strings.Contains(string(r.Raw), `"provider":"google"`) || strings.Contains(string(r.Raw), "g-ana") {
		t.Fatalf("identities (subject must not leak): %s", r.Raw)
	}
	e.k.ID.Flush()
	if len(e.k.Mailer.To("ana@example.com", identity.MailIdentityLinked)) != 1 {
		t.Fatal("no identity_linked mail")
	}
	// Same subject again (even with another e-mail now): same account.
	c2 := identitytest.NewClient(t, e.url)
	e.signIn(t, c2, "google", "", fakeUser{ID: "g-ana", Email: "new@example.com", Verified: true})
	if r := c2.Do("GET", "/auth/me", nil); !strings.Contains(string(r.Raw), `"email":"ana@example.com"`) {
		t.Fatalf("second sign-in: %s", r.Raw)
	}
	// GitHub with the same verified address links to the same account.
	c3 := identitytest.NewClient(t, e.url)
	e.signIn(t, c3, "github", "?redirect=/dash", fakeUser{ID: "77", Email: "ana@example.com", Name: "Ana"})
	if list, _ := e.k.Store.ExternalIdentitiesOf(t.Context(), a.ID); len(list) != 2 {
		t.Fatalf("links: %d", len(list))
	}
}

func TestOAuthStateAndErrors(t *testing.T) {
	e := newOAuthServer(t, identity.Config{})
	c := identitytest.NewClient(t, e.url)
	if r := get(t, c, "GET", "/auth/oauth/unknown"); r.StatusCode != 404 {
		t.Fatalf("unknown provider: %d", r.StatusCode)
	}

	// Login CSRF: a callback this browser did not start is refused.
	start := get(t, c, "GET", "/auth/oauth/google")
	cb := e.f.approve(start.Header.Get("Location"), ana)
	victim := identitytest.NewClient(t, e.url)
	if loc := e.callback(t, victim, "google", cb); loc != "https://app.test/login?error=oauth_state" {
		t.Fatalf("foreign callback: %q", loc)
	}
	// Wrong state with the right cookie.
	bad := url.Values{"code": cb["code"], "state": {"x" + cb.Get("state")}}
	if loc := e.callback(t, c, "google", bad); !strings.Contains(loc, "error=oauth_state") {
		t.Fatalf("wrong state: %q", loc)
	}
	// The cookie is spent by any callback: a replay finds none.
	if loc := e.callback(t, c, "google", cb); !strings.Contains(loc, "error=oauth_state") {
		t.Fatalf("replay: %q", loc)
	}
	// Expired state.
	start = get(t, c, "GET", "/auth/oauth/google")
	cb = e.f.approve(start.Header.Get("Location"), ana)
	e.k.Clock.Advance(11 * time.Minute)
	if loc := e.callback(t, c, "google", cb); !strings.Contains(loc, "error=oauth_state") {
		t.Fatalf("expired: %q", loc)
	}
	// Provider error and a code PKCE does not match.
	start = get(t, c, "GET", "/auth/oauth/google?redirect=/x")
	st := e.f.approve(start.Header.Get("Location"), ana).Get("state")
	if loc := e.callback(t, c, "google", url.Values{"error": {"access_denied"}, "state": {st}}); loc != "https://app.test/x?error=oauth_denied" {
		t.Fatalf("denied: %q", loc)
	}
	start = get(t, c, "GET", "/auth/oauth/google")
	cb = e.f.approve(start.Header.Get("Location"), ana)
	e.f.mu.Lock()
	g := e.f.codes[cb.Get("code")]
	g.challenge = "tampered"
	e.f.codes[cb.Get("code")] = g
	e.f.mu.Unlock()
	if loc := e.callback(t, c, "google", cb); !strings.Contains(loc, "error=oauth_failed") {
		t.Fatalf("PKCE mismatch: %q", loc)
	}
	// Unverified provider e-mail: nothing created.
	if loc := e.signIn(t, c, "google", "", fakeUser{ID: "g-x", Email: "x@example.com"}); !strings.Contains(loc, "error=email_not_verified") {
		t.Fatalf("unverified: %q", loc)
	}
	if _, err := e.k.Store.AccountByEmail(t.Context(), "x@example.com"); err == nil {
		t.Fatal("account created from an unverified e-mail")
	}
}

func TestOAuthRedirects(t *testing.T) {
	e := newOAuthServer(t, identity.Config{TrustedOrigins: []string{"https://admin.example.com"}})
	c := identitytest.NewClient(t, e.url)
	for _, bad := range []string{"https://evil.example/", "//evil.example", "/\\evil.example", "javascript:alert(1)",
		"https://app.test.evil.example/", "https://user@app.test/", "http://admin.example.com.evil/"} {
		if r := get(t, c, "GET", "/auth/oauth/google?redirect="+url.QueryEscape(bad)); r.StatusCode != 422 {
			t.Fatalf("redirect %q accepted: %d", bad, r.StatusCode)
		}
	}
	if loc := e.signIn(t, c, "google", "?redirect="+url.QueryEscape("/app?tab=1"), ana); loc != "https://app.test/app?tab=1" {
		t.Fatalf("path: %q", loc)
	}
	c2 := identitytest.NewClient(t, e.url)
	if loc := e.signIn(t, c2, "google", "?redirect="+url.QueryEscape("https://admin.example.com/home"), ana); loc != "https://admin.example.com/home" {
		t.Fatalf("trusted origin: %q", loc)
	}
}

func TestOAuthTokenMode(t *testing.T) {
	e := newOAuthServer(t, identity.Config{})
	c := identitytest.NewClient(t, e.url)
	if r := get(t, c, "GET", "/auth/oauth/google?mode=token"); r.StatusCode != 422 {
		t.Fatalf("token mode without code_challenge: %d", r.StatusCode)
	}
	verifier := "a-client-verifier-of-enough-length-0123456789"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	loc := e.signIn(t, c, "google", "?mode=token&redirect=/cb&code_challenge="+challenge, ana)
	code, ok := strings.CutPrefix(loc, "https://app.test/cb#login_code=")
	if !ok {
		t.Fatalf("landing: %q", loc)
	}
	if r := c.Do("GET", "/auth/me", nil); r.Status != 401 {
		t.Fatal("token mode set a cookie")
	}
	r := c.Do("POST", "/auth/oauth/exchange", map[string]any{"login_code": code, "code_verifier": verifier})
	if r.Status != 200 || r.Str("access_token") == "" || !slices.Equal(amrOf(r), []any{"fed"}) {
		t.Fatalf("exchange: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/oauth/exchange", map[string]any{"login_code": code, "code_verifier": verifier}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("exchange twice: %d", r.Status)
	}
	// A stolen code is useless without the verifier.
	loc = e.signIn(t, c, "google", "?mode=token&code_challenge="+challenge, ana)
	code = loc[strings.Index(loc, "login_code=")+len("login_code="):]
	if r := c.Do("POST", "/auth/oauth/exchange", map[string]any{"login_code": code, "code_verifier": "wrong-verifier"}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("wrong verifier: %d", r.Status)
	}
	// Expiry.
	loc = e.signIn(t, c, "google", "?mode=token&code_challenge="+challenge, ana)
	code = loc[strings.Index(loc, "login_code=")+len("login_code="):]
	e.k.Clock.Advance(3 * time.Minute)
	if r := c.Do("POST", "/auth/oauth/exchange", map[string]any{"login_code": code, "code_verifier": verifier}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("expired code: %d", r.Status)
	}
}

func TestOAuthExistingAccounts(t *testing.T) {
	e := newOAuthServer(t, identity.Config{MailPerAddress: 50})
	c := identitytest.NewClient(t, e.url)

	// A verified local account is linked; its password keeps working.
	e.signUp(t, c, "ana@example.com")
	e.signIn(t, c, "google", "", ana)
	if r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"}); r.Status != 200 {
		t.Fatalf("password after link: %d", r.Status)
	}

	// An unverified one (maybe an attacker's pre-registration) is verified
	// by the provider and loses the unproven password.
	if r := c.Do("POST", "/auth/register", map[string]any{"email": "bia@example.com", "password": pw}); r.Status != 202 {
		t.Fatal(r.Status)
	}
	e.signIn(t, identitytest.NewClient(t, e.url), "google", "", fakeUser{ID: "g-bia", Email: "bia@example.com", Verified: true})
	if r := c.Do("POST", "/auth/login", map[string]any{"email": "bia@example.com", "password": pw, "mode": "token"}); r.Code() != "INVALID_CREDENTIALS" {
		t.Fatalf("pre-hijack password: %d %s", r.Status, r.Raw)
	}

	// Disabled account.
	a, _ := e.k.Store.AccountByEmail(t.Context(), "ana@example.com")
	a.Status = identity.StatusDisabled
	_ = e.k.Store.UpdateAccount(t.Context(), a)
	if loc := e.signIn(t, identitytest.NewClient(t, e.url), "google", "", ana); !strings.Contains(loc, "error=account_disabled") {
		t.Fatalf("disabled: %q", loc)
	}
}

func TestOAuthRespectsMFA(t *testing.T) {
	e := newOAuthServer(t, identity.Config{})
	c := identitytest.NewClient(t, e.url)
	e.signUp(t, c, "ana@example.com")
	first := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"})
	secret, _ := enableTOTP(t, e.server, c, bearerOf(first))

	b := identitytest.NewClient(t, e.url)
	loc := e.signIn(t, b, "google", "", ana)
	ch, ok := strings.CutPrefix(loc, "https://app.test/#mfa_challenge=")
	if !ok {
		t.Fatalf("landing: %q", loc)
	}
	if r := b.Do("GET", "/auth/me", nil); r.Status != 401 {
		t.Fatal("signed in without the second factor")
	}
	ch, _ = url.QueryUnescape(ch)
	r := b.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": identitytest.TOTPCode(t, secret, e.k.Clock.Now())}, "Sec-Fetch-Site", "same-origin")
	if r.Status != 200 || !slices.Equal(amrOf(r), []any{"fed", "otp"}) {
		t.Fatalf("second factor: %d %s", r.Status, r.Raw)
	}
}

func TestOAuthLinkAndUnlink(t *testing.T) {
	e := newOAuthServer(t, identity.Config{SudoTTL: time.Minute})
	c := identitytest.NewClient(t, e.url)
	e.signUp(t, c, "ana@example.com")
	auth := bearerOf(c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"}))

	link := func(provider string, u fakeUser) string {
		t.Helper()
		r := c.Do("POST", "/auth/oauth/"+provider+"/link", map[string]any{"redirect": "/settings"}, auth...)
		if r.Status != 200 {
			t.Fatalf("link start: %d %s", r.Status, r.Raw)
		}
		return e.callback(t, c, provider, e.f.approve(r.Str("url"), u))
	}
	// A GitHub user with another address links to the caller's account.
	if loc := link("github", fakeUser{ID: "42", Email: "ana@work.example", Name: "Ana"}); loc != "https://app.test/settings?linked=github" {
		t.Fatalf("link: %q", loc)
	}
	// A subject linked to someone else is refused.
	e.signIn(t, identitytest.NewClient(t, e.url), "google", "", fakeUser{ID: "g-bia", Email: "bia@example.com", Verified: true})
	if loc := link("google", fakeUser{ID: "g-bia", Email: "bia@example.com", Verified: true}); !strings.Contains(loc, "error=identity_in_use") {
		t.Fatalf("taken subject: %q", loc)
	}
	r := c.Do("GET", "/auth/identities", nil, auth...)
	list, _ := r.Body["identities"].([]any)
	if len(list) != 1 {
		t.Fatalf("identities: %s", r.Raw)
	}
	xid := list[0].(map[string]any)["id"].(string)

	// The other account cannot remove it; sudo is required.
	bia := identitytest.NewClient(t, e.url)
	e.signIn(t, bia, "google", "", fakeUser{ID: "g-bia", Email: "bia@example.com", Verified: true})
	if r := bia.Do("DELETE", "/auth/identities/"+xid, nil, "Sec-Fetch-Site", "same-origin"); r.Status != 404 {
		t.Fatalf("someone else's link: %d", r.Status)
	}
	e.k.Clock.Advance(2 * time.Minute)
	if r := c.Do("DELETE", "/auth/identities/"+xid, nil, auth...); r.Code() != "REAUTH_REQUIRED" {
		t.Fatalf("without sudo: %d", r.Status)
	}
	if r := c.Do("POST", "/auth/oauth/github/link", nil, auth...); r.Code() != "REAUTH_REQUIRED" {
		t.Fatalf("link without sudo: %d", r.Status)
	}
	c.Do("POST", "/auth/confirm-password", map[string]any{"password": pw}, auth...)
	if r := c.Do("DELETE", "/auth/identities/"+xid, nil, auth...); r.Status != 204 {
		t.Fatalf("unlink: %d %s", r.Status, r.Raw)
	}

	// Bia has no password: her only link stays. (Without a password, a
	// fresh sign-in is how she gets sudo.)
	e.signIn(t, bia, "google", "", fakeUser{ID: "g-bia", Email: "bia@example.com", Verified: true})
	r = bia.Do("GET", "/auth/identities", nil)
	bid := r.Body["identities"].([]any)[0].(map[string]any)["id"].(string)
	if r := bia.Do("DELETE", "/auth/identities/"+bid, nil, "Sec-Fetch-Site", "same-origin"); r.Code() != "LAST_SIGN_IN_METHOD" {
		t.Fatalf("last method: %d %s", r.Status, r.Raw)
	}
}

func TestOAuthSignUpDisabled(t *testing.T) {
	e := newOAuthServer(t, identity.Config{OAuthDisableSignUp: true})
	c := identitytest.NewClient(t, e.url)
	if loc := e.signIn(t, c, "google", "", ana); !strings.Contains(loc, "error=signup_disabled") {
		t.Fatalf("landing: %q", loc)
	}
	e.signUp(t, c, "ana@example.com")
	if loc := e.signIn(t, c, "google", "", ana); loc != "https://app.test/" {
		t.Fatalf("existing account: %q", loc)
	}
}
