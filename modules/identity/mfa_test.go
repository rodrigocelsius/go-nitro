package identity_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// enableTOTP turns TOTP on through the API and returns the base32 secret
// and the recovery codes; the clock moves past the confirming step.
func enableTOTP(t *testing.T, s *server, c *identitytest.Client, auth []string) (string, []string) {
	t.Helper()
	r := c.Do("POST", "/auth/mfa/totp", nil, auth...)
	if r.Status != 200 || !strings.HasPrefix(r.Str("uri"), "otpauth://totp/") || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("start: %d %s", r.Status, r.Raw)
	}
	secret, setup := r.Str("secret"), r.Str("setup_token")
	r = c.Do("POST", "/auth/mfa/totp/confirm", map[string]any{"setup_token": setup, "code": identitytest.TOTPCode(t, secret, s.k.Clock.Now())}, auth...)
	if r.Status != 200 {
		t.Fatalf("confirm: %d %s", r.Status, r.Raw)
	}
	var codes []string
	for _, x := range r.Body["recovery_codes"].([]any) {
		codes = append(codes, x.(string))
	}
	s.k.Clock.Advance(30 * time.Second)
	return secret, codes
}

func loginChallenge(t *testing.T, c *identitytest.Client, addr string) string {
	t.Helper()
	r := c.Do("POST", "/auth/login", map[string]any{"email": addr, "password": pw, "mode": "token"})
	if r.Status != 401 || r.Code() != "MFA_REQUIRED" || r.Body["mfa_required"] != true || r.Str("challenge") == "" {
		t.Fatalf("login with MFA: %d %s", r.Status, r.Raw)
	}
	return r.Str("challenge")
}

func TestMFAFlow(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, Audit: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	login := func() *identitytest.Response {
		return c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"})
	}
	other, first := login(), login()
	auth := bearerOf(first)

	if r := c.Do("GET", "/auth/mfa", nil, auth...); r.Status != 200 || r.Body["totp"] != false {
		t.Fatalf("status before: %s", r.Raw)
	}
	r := c.Do("POST", "/auth/mfa/totp", nil, auth...)
	secret, setup := r.Str("secret"), r.Str("setup_token")
	if r := c.Do("POST", "/auth/mfa/totp/confirm", map[string]any{"setup_token": setup, "code": "000000"}, auth...); r.Status != 401 || r.Code() != "MFA_INVALID_CODE" {
		t.Fatalf("wrong confirm code: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/mfa/totp/confirm", map[string]any{"setup_token": setup + "x", "code": "000000"}, auth...); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("tampered setup token: %d %s", r.Status, r.Raw)
	}
	confirmCode := identitytest.TOTPCode(t, secret, s.k.Clock.Now())
	r = c.Do("POST", "/auth/mfa/totp/confirm", map[string]any{"setup_token": setup, "code": confirmCode}, auth...)
	codes, _ := r.Body["recovery_codes"].([]any)
	if r.Status != 200 || len(codes) != identity.RecoveryCodeCount {
		t.Fatalf("confirm: %d %s", r.Status, r.Raw)
	}
	s.k.ID.Flush()
	if len(s.k.Mailer.To("ana@example.com")) == 0 || s.k.Mailer.To("ana@example.com")[len(s.k.Mailer.To("ana@example.com"))-1].Kind != identity.MailMFAEnabled {
		t.Fatal("no mfa_enabled alert")
	}
	if r := c.Do("GET", "/auth/me", nil, bearerOf(other)...); r.Status != 401 {
		t.Fatalf("other session survived enabling MFA: %d", r.Status)
	}
	if r := c.Do("GET", "/auth/me", nil, auth...); r.Status != 200 || !strings.Contains(string(r.Raw), `"mfa":true`) {
		t.Fatalf("current session: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/mfa/totp/confirm", map[string]any{"setup_token": setup, "code": confirmCode}, auth...); r.Status != 409 {
		t.Fatalf("confirm twice: %d", r.Status)
	}
	if r := c.Do("POST", "/auth/mfa/totp", nil, auth...); r.Status != 409 || r.Code() != "MFA_ALREADY_ENABLED" {
		t.Fatalf("start while on: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("GET", "/auth/mfa", nil, auth...); r.Body["totp"] != true || r.Body["recovery_codes_left"] != float64(10) {
		t.Fatalf("status after: %s", r.Raw)
	}

	// Sign in: the code used to confirm (same step) is spent.
	ch := loginChallenge(t, c, "ana@example.com")
	if r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": confirmCode}); r.Code() != "MFA_INVALID_CODE" {
		t.Fatalf("replayed confirm code: %d %s", r.Status, r.Raw)
	}
	s.k.Clock.Advance(30 * time.Second)
	code := identitytest.TOTPCode(t, secret, s.k.Clock.Now())
	r = c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": code})
	amr, _ := r.Body["session"].(map[string]any)["amr"].([]any)
	if r.Status != 200 || r.Str("access_token") == "" || !slices.Contains(amr, any("otp")) {
		t.Fatalf("login/mfa: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": code}); r.Status != 401 {
		t.Fatalf("same code twice: %d", r.Status)
	}
	// Recovery code, typed loosely; once only.
	rc := strings.ToUpper(strings.ReplaceAll(codes[3].(string), "-", " "))
	ch = loginChallenge(t, c, "ana@example.com")
	r = c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": rc})
	if r.Status != 200 || !strings.Contains(string(r.Raw), `"amr":["pwd","mfa"]`) {
		t.Fatalf("recovery login: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": loginChallenge(t, c, "ana@example.com"), "code": rc}); r.Status != 401 {
		t.Fatalf("recovery code reused: %d", r.Status)
	}
	if r := c.Do("GET", "/auth/mfa", nil, auth...); r.Body["recovery_codes_left"] != float64(9) {
		t.Fatalf("left: %s", r.Raw)
	}
	s.k.ID.Flush()
	if got := s.k.Mailer.To("ana@example.com"); got[len(got)-1].Kind != identity.MailRecoveryCodeUsed {
		t.Fatal("no recovery_code_used alert")
	}

	// New recovery codes and turning TOTP off need sudo and a code.
	s.k.Clock.Advance(11 * time.Minute)
	if r := c.Do("POST", "/auth/mfa/recovery-codes", map[string]any{"code": "000000"}, auth...); r.Code() != "REAUTH_REQUIRED" {
		t.Fatalf("regenerate without sudo: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/confirm-password", map[string]any{"password": pw}, auth...); r.Status != 200 {
		t.Fatalf("sudo: %d", r.Status)
	}
	r = c.Do("POST", "/auth/mfa/recovery-codes", map[string]any{"code": identitytest.TOTPCode(t, secret, s.k.Clock.Now())}, auth...)
	if fresh, _ := r.Body["recovery_codes"].([]any); r.Status != 200 || len(fresh) != 10 || slices.Contains(fresh, codes[0]) {
		t.Fatalf("regenerate: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": loginChallenge(t, c, "ana@example.com"), "code": codes[0]}); r.Status != 401 {
		t.Fatal("old recovery code still works")
	}
	s.k.Clock.Advance(30 * time.Second)
	if r := c.Do("DELETE", "/auth/mfa/totp", map[string]any{"code": "123456"}, auth...); r.Code() != "MFA_INVALID_CODE" {
		t.Fatalf("disable with a wrong code: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("DELETE", "/auth/mfa/totp", map[string]any{"code": identitytest.TOTPCode(t, secret, s.k.Clock.Now())}, auth...); r.Status != 200 {
		t.Fatalf("disable: %d %s", r.Status, r.Raw)
	}
	s.k.ID.Flush()
	if got := s.k.Mailer.To("ana@example.com"); got[len(got)-1].Kind != identity.MailMFADisabled {
		t.Fatal("no mfa_disabled alert")
	}
	if r := login(); r.Status != 200 {
		t.Fatalf("login after disabling MFA: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("DELETE", "/auth/mfa/totp", map[string]any{"code": "123456"}, auth...); r.Code() != "MFA_NOT_ENABLED" {
		t.Fatalf("disable twice: %d %s", r.Status, r.Raw)
	}
	ev, _ := s.k.ID.Activity(context.Background(), mustPrincipal(t, s, first), 20)
	var types []string
	for _, e := range ev {
		types = append(types, string(e.Type))
	}
	for _, want := range []identity.EventType{identity.EventMFAEnabled, identity.EventMFADisabled, identity.EventRecoveryCodeUsed, identity.EventRecoveryCodesNew} {
		if !slices.Contains(types, string(want)) {
			t.Errorf("event %s missing: %v", want, types)
		}
	}
}

func mustPrincipal(t *testing.T, s *server, login *identitytest.Response) *identity.Principal {
	t.Helper()
	p, err := s.k.ID.AuthenticateBearer(context.Background(), login.Str("access_token"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMFABruteForceAndDrift(t *testing.T) {
	s := newServer(t, identity.Config{Development: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	auth := bearerOf(c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"}))
	secret, _ := enableTOTP(t, s, c, auth)

	ch := loginChallenge(t, c, "ana@example.com")
	for i := range 5 {
		if r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": "00000" + string(rune('0'+i))}); r.Status != 401 {
			t.Fatalf("wrong code %d: %d", i, r.Status)
		}
	}
	good := identitytest.TOTPCode(t, secret, s.k.Clock.Now())
	r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": good})
	if r.Status != 429 || r.Header.Get("Retry-After") == "" {
		t.Fatalf("after 5 failures: %d %v", r.Status, r.Header)
	}
	// The window passes; a code from the previous step (clock drift) still works.
	s.k.Clock.Advance(15 * time.Minute)
	ch = loginChallenge(t, c, "ana@example.com")
	prev := identitytest.TOTPCode(t, secret, s.k.Clock.Now().Add(-30*time.Second))
	if r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": prev}); r.Status != 200 {
		t.Fatalf("drift -1 step: %d %s", r.Status, r.Raw)
	}
	twoBack := identitytest.TOTPCode(t, secret, s.k.Clock.Now().Add(-61*time.Second))
	if r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": loginChallenge(t, c, "ana@example.com"), "code": twoBack}); r.Status != 401 {
		t.Fatalf("drift -2 steps accepted: %d", r.Status)
	}
}

func TestMFAChallengeIntegrity(t *testing.T) {
	s := newServer(t, identity.Config{Development: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	auth := bearerOf(c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"}))
	secret, _ := enableTOTP(t, s, c, auth)
	code := func() string { return identitytest.TOTPCode(t, secret, s.k.Clock.Now()) }

	ch := loginChallenge(t, c, "ana@example.com")
	payload, mac, _ := strings.Cut(ch, ".")
	for _, bad := range []string{"", "garbage", payload, payload + ".AAAA", "e30." + mac, strings.Repeat("a", 2000)} {
		if r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": bad, "code": code()}); r.Status != 400 || r.Code() != "TOKEN_INVALID" {
			t.Fatalf("challenge %.20q: %d %s", bad, r.Status, r.Raw)
		}
	}
	s.k.Clock.Advance(6 * time.Minute)
	if r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": code()}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("expired challenge: %d", r.Status)
	}
	// Disabling the account (sessions reset) voids pending challenges.
	ch = loginChallenge(t, c, "ana@example.com")
	s.k.Clock.Advance(time.Second)
	a, _ := s.k.ID.AccountByEmail(context.Background(), "ana@example.com")
	_ = s.k.ID.DisableAccount(context.Background(), a.ID)
	_ = s.k.ID.EnableAccount(context.Background(), a.ID)
	if r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": code()}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("challenge from before a reset: %d %s", r.Status, r.Raw)
	}
	// The stored secret is sealed, never the base32 secret.
	stored, _ := s.k.Store.AccountByID(context.Background(), a.ID)
	if !strings.HasPrefix(stored.MFASecret, "v1.") || strings.Contains(stored.MFASecret, secret) {
		t.Fatalf("secret at rest: %q", stored.MFASecret)
	}
}

func TestMFAConcurrentCode(t *testing.T) {
	k := identitytest.New(t, identity.Config{SkipEmailVerification: true})
	ctx := context.Background()
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: pw}, identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	cr, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw}, identity.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := k.ID.AuthenticateBearer(ctx, cr.AccessToken)
	setup, err := k.ID.StartTOTP(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.ConfirmTOTP(ctx, p, setup.SetupToken, identitytest.TOTPCode(t, setup.Secret, k.Clock.Now()), identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	k.Clock.Advance(30 * time.Second)
	code := identitytest.TOTPCode(t, setup.Secret, k.Clock.Now())
	var wins atomic.Int64
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw}, identity.Meta{})
			var ch *identity.MFAChallenge
			if !errors.As(err, &ch) || !errors.Is(err, identity.ErrMFARequired) {
				t.Errorf("login: %v", err)
				return
			}
			if _, err := k.ID.LoginMFA(ctx, ch.Challenge, code, identity.Meta{}); err == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("one TOTP code signed in %d times", wins.Load())
	}
}

func TestMFARequiredRoles(t *testing.T) {
	az := authz.MustNew(azPerms, azRoles)
	k := identitytest.New(t, identity.Config{Development: true, SkipEmailVerification: true, MFARequiredRoles: []string{"admin"}}, identity.WithAuthorizer(az))
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.ID.Mount(app, "/auth")
	api := app.Group("/api", k.ID.Middleware())
	api.Get("/reports", okHandler, authz.Can("reports.export"))
	api.Get("/step-up", okHandler, authz.RequireMFA())
	s := &server{k: k, app: app, url: identitytest.Serve(t, app)}
	c := identitytest.NewClient(t, s.url)
	s.account(t, "ana@example.com", [2]string{"admin", ""})

	pwd := bearerOf(s.token(t, c, "ana@example.com"))
	for path, want := range map[string]int{"/api/reports": 403, "/api/step-up": 403} {
		if r := c.Do("GET", path, nil, pwd...); r.Status != want {
			t.Errorf("password-only %s = %d", path, r.Status)
		}
	}
	secret, _ := enableTOTP(t, s, c, pwd)
	ch := loginChallenge(t, c, "ana@example.com")
	r := c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": identitytest.TOTPCode(t, secret, k.Clock.Now())})
	mfa := bearerOf(r)
	for _, path := range []string{"/api/reports", "/api/step-up"} {
		if r := c.Do("GET", path, nil, mfa...); r.Status != 200 {
			t.Errorf("MFA session %s = %d %s", path, r.Status, r.Raw)
		}
	}
}

func TestMFACookieLoginIsSameOrigin(t *testing.T) {
	s := newServer(t, identity.Config{Development: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	auth := bearerOf(c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"}))
	secret, _ := enableTOTP(t, s, c, auth)

	r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw}, "Sec-Fetch-Site", "same-origin")
	if r.Status != 401 || r.Code() != "MFA_REQUIRED" {
		t.Fatalf("cookie login: %d %s", r.Status, r.Raw)
	}
	ch := r.Str("challenge")
	code := identitytest.TOTPCode(t, secret, s.k.Clock.Now())
	// A cross-site page cannot finish it in the victim's browser (login CSRF).
	r = c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": code}, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example")
	if r.Status != 403 || r.Code() != "CROSS_ORIGIN_REJECTED" {
		t.Fatalf("cross-site login/mfa: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": ch, "code": code}, "Sec-Fetch-Site", "same-origin")
	if r.Status != 200 || r.Str("access_token") != "" || !strings.Contains(r.Header.Get("Set-Cookie"), "nitro_session=") {
		t.Fatalf("same-origin login/mfa: %d %s %v", r.Status, r.Raw, r.Header)
	}
	if r := c.Do("GET", "/auth/me", nil); r.Status != 200 || !strings.Contains(string(r.Raw), `"otp"`) {
		t.Fatalf("cookie session after MFA: %d %s", r.Status, r.Raw)
	}
}
