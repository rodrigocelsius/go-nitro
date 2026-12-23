package identity_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/otp"
)

const pw = "correct horse battery"

var ctx = context.Background()

func meta() identity.Meta { return identity.Meta{IP: "203.0.113.7", UserAgent: "test"} }

// register signs up and verifies addr, returning the account.
func register(t *testing.T, k *identitytest.Kit, addr string) *identity.Account {
	t.Helper()
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: addr, Password: pw, Name: "Ana"}, meta()); err != nil {
		t.Fatalf("Register: %v", err)
	}
	k.ID.Flush()
	if err := k.ID.VerifyEmail(ctx, k.Mailer.Token(addr, identity.MailVerifyEmail)); err != nil {
		t.Fatalf("VerifyEmail: %v", err)
	}
	a, err := k.ID.AccountByEmail(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func login(t *testing.T, k *identitytest.Kit, addr string, kind identity.SessionKind) *identity.Credentials {
	t.Helper()
	c, err := k.ID.Login(ctx, identity.LoginInput{Email: addr, Password: pw, Kind: kind}, meta())
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	return c
}

func principal(t *testing.T, k *identitytest.Kit, c *identity.Credentials) *identity.Principal {
	t.Helper()
	var p *identity.Principal
	var err error
	if c.Kind == identity.KindCookie {
		p, err = k.ID.AuthenticateCookie(ctx, c.CookieValue)
	} else {
		p, err = k.ID.AuthenticateBearer(ctx, c.AccessToken)
	}
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	return p
}

func TestRegisterVerifyLogin(t *testing.T) {
	var events []identity.EventType
	var mu sync.Mutex
	var hooked string
	k := identitytest.New(t, identity.Config{}, identity.WithHooks(identity.Hooks{
		OnRegister: func(_ context.Context, a *identity.Account) error { hooked = a.ID; return nil },
		OnEvent: func(_ context.Context, e identity.Event) {
			mu.Lock()
			events = append(events, e.Type)
			mu.Unlock()
		},
	}))
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: " Ana@Example.com ", Password: pw, Name: "Ana"}, meta()); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	a, _ := k.ID.AccountByEmail(ctx, "ana@example.com")
	if a == nil || hooked != a.ID || a.EmailVerified() {
		t.Fatalf("account %+v, hook %q", a, hooked)
	}
	// Unverified accounts cannot sign in (after the password matched).
	if _, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw}, meta()); !errors.Is(err, identity.ErrEmailNotVerified) {
		t.Fatalf("unverified login = %v", err)
	}
	tok := k.Mailer.Token("ana@example.com", identity.MailVerifyEmail)
	if tok == "" {
		t.Fatal("no verification mail")
	}
	if err := k.ID.VerifyEmail(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if err := k.ID.VerifyEmail(ctx, tok); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("token reused: %v", err)
	}
	c := login(t, k, "ANA@example.com", identity.KindToken)
	if c.AccessToken == "" || c.RefreshToken == "" || c.ExpiresIn != 900 || c.Account.LastSignInAt == nil {
		t.Fatalf("credentials %+v", c)
	}
	p := principal(t, k, c)
	if p.AccountID != a.ID || p.Email != a.Email || len(p.AMR) != 1 || p.AMR[0] != identity.AMRPassword {
		t.Fatalf("principal %+v", p)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []identity.EventType{identity.EventRegistered, identity.EventLoginFailed, identity.EventEmailVerified, identity.EventLoginSucceeded}
	if len(events) < 3 || events[0] != want[0] || events[len(events)-1] != want[3] {
		t.Fatalf("events %v", events)
	}
}

func TestSkipEmailVerification(t *testing.T) {
	k := identitytest.New(t, identity.Config{SkipEmailVerification: true})
	_ = k.ID.Register(ctx, identity.RegisterInput{Email: "a@x.com", Password: pw}, meta())
	login(t, k, "a@x.com", identity.KindCookie)
}

func TestRegisterExistingIsUniform(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	register(t, k, "ana@example.com")
	k.Mailer.Reset()
	// Same answer (nil) for a registered address; the owner gets a notice.
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: "another long password"}, meta()); err != nil {
		t.Fatalf("Register existing = %v", err)
	}
	k.ID.Flush()
	if got := k.Mailer.To("ana@example.com", identity.MailAccountExists); len(got) != 1 {
		t.Fatalf("account-exists notices: %d", len(got))
	}
	// The password did not change.
	login(t, k, "ana@example.com", identity.KindToken)

	// An unverified address gets a fresh verification link instead.
	_ = k.ID.Register(ctx, identity.RegisterInput{Email: "bob@example.com", Password: pw}, meta())
	k.ID.Flush()
	first := k.Mailer.Token("bob@example.com", identity.MailVerifyEmail)
	_ = k.ID.Register(ctx, identity.RegisterInput{Email: "bob@example.com", Password: pw}, meta())
	k.ID.Flush()
	second := k.Mailer.Token("bob@example.com", identity.MailVerifyEmail)
	if first == second {
		t.Fatal("no new verification link")
	}
	if err := k.ID.VerifyEmail(ctx, first); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("superseded token accepted: %v", err)
	}
}

func TestRegisterValidation(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	cases := []identity.RegisterInput{
		{Email: "not-an-email", Password: pw},
		{Email: "a@x.com", Password: "short"},
		{Email: "a@x.com", Password: "password123456"},
		{Email: "a@x.com", Password: pw, Name: "bad\x00name"},
	}
	for _, in := range cases {
		err := k.ID.Register(ctx, in, meta())
		var e *identity.Error
		if !errors.As(err, &e) || e.Status != 422 {
			t.Errorf("Register(%+v) = %v, want 422", in, err)
		}
	}
}

func TestOnRegisterErrorRollsBack(t *testing.T) {
	boom := errors.New("profile insert failed")
	k := identitytest.New(t, identity.Config{}, identity.WithHooks(identity.Hooks{
		OnRegister: func(context.Context, *identity.Account) error { return boom },
	}))
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "a@x.com", Password: pw}, meta()); !errors.Is(err, boom) {
		t.Fatalf("Register = %v", err)
	}
	k.ID.Flush()
	if _, err := k.ID.AccountByEmail(ctx, "a@x.com"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatal("account kept after hook failure")
	}
	if len(k.Mailer.Messages()) != 0 {
		t.Fatal("mail sent for a rolled-back registration")
	}
}

func TestLoginFailuresAreUniformAndThrottled(t *testing.T) {
	k := identitytest.New(t, identity.Config{LoginMaxFailures: 3})
	register(t, k, "ana@example.com")
	a, _ := k.ID.AccountByEmail(ctx, "ana@example.com")
	bad := []identity.LoginInput{
		{Email: "nobody@example.com", Password: pw},
		{Email: "ana@example.com", Password: "wrong password here"},
		{Email: "", Password: pw},
	}
	for _, in := range bad {
		if _, err := k.ID.Login(ctx, in, meta()); err != identity.ErrInvalidCredentials {
			t.Fatalf("Login(%q) = %v, want the shared ErrInvalidCredentials", in.Email, err)
		}
	}
	// Disabled accounts answer the same.
	_ = k.ID.DisableAccount(ctx, a.ID)
	if _, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw}, meta()); err != identity.ErrInvalidCredentials {
		t.Fatalf("disabled login = %v", err)
	}
	_ = k.ID.EnableAccount(ctx, a.ID)
	// 2 failures counted so far (wrong password + disabled): one more blocks.
	_, _ = k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: "wrong password here"}, meta())
	_, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw}, meta())
	var e *identity.Error
	if !errors.As(err, &e) || e.Code != "TOO_MANY_ATTEMPTS" || e.RetryAfter <= 0 {
		t.Fatalf("blocked login = %v", err)
	}
	// No permanent lock-out: the window passes.
	k.Clock.Advance(16 * time.Minute)
	login(t, k, "ana@example.com", identity.KindToken)
}

func TestLegacyHashIsUpgradedOnLogin(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	a := register(t, k, "ana@example.com")
	weak := &identity.Argon2id{Memory: 32, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	h, _ := weak.Hash(pw)
	a.PasswordHash = h
	_ = k.Store.UpdateAccount(ctx, a)
	login(t, k, "ana@example.com", identity.KindToken)
	b, _ := k.ID.AccountByEmail(ctx, "ana@example.com")
	if b.PasswordHash == h {
		t.Fatal("hash not upgraded")
	}
	login(t, k, "ana@example.com", identity.KindToken)
}

func TestRefreshRotationAndReuse(t *testing.T) {
	var reused int
	k := identitytest.New(t, identity.Config{}, identity.WithHooks(identity.Hooks{
		OnEvent: func(_ context.Context, e identity.Event) {
			if e.Type == identity.EventRefreshReused {
				reused++
			}
		},
	}))
	register(t, k, "ana@example.com")
	c1 := login(t, k, "ana@example.com", identity.KindToken)
	k.Clock.Advance(time.Minute)
	c2, err := k.ID.Refresh(ctx, c1.RefreshToken, meta())
	if err != nil || c2.RefreshToken == c1.RefreshToken || c2.Session.ID != c1.Session.ID {
		t.Fatalf("Refresh = %+v %v", c2, err)
	}
	// Within the grace window the old token fails but the session survives.
	if _, err := k.ID.Refresh(ctx, c1.RefreshToken, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("grace reuse = %v", err)
	}
	k.Clock.Advance(time.Minute)
	c3, err := k.ID.Refresh(ctx, c2.RefreshToken, meta())
	if err != nil {
		t.Fatal(err)
	}
	// Reuse after the grace window: theft. The whole session dies.
	k.Clock.Advance(time.Minute)
	if _, err := k.ID.Refresh(ctx, c2.RefreshToken, meta()); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("reuse = %v", err)
	}
	if _, err := k.ID.Refresh(ctx, c3.RefreshToken, meta()); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("legit token after theft = %v", err)
	}
	if _, err := k.ID.AuthenticateBearer(ctx, c3.AccessToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("access token after theft = %v", err)
	}
	if reused != 1 {
		t.Fatalf("refresh_reused events: %d", reused)
	}
	// Garbage and cookie values are not refresh tokens.
	cookie := login(t, k, "ana@example.com", identity.KindCookie)
	for _, bad := range []string{"", "x.y", cookie.CookieValue} {
		if _, err := k.ID.Refresh(ctx, bad, meta()); !errors.Is(err, identity.ErrTokenInvalid) {
			t.Errorf("Refresh(%q) = %v", bad, err)
		}
	}
}

func TestConcurrentRefreshHasOneWinner(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	register(t, k, "ana@example.com")
	c := login(t, k, "ana@example.com", identity.KindToken)
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := k.ID.Refresh(ctx, c.RefreshToken, meta()); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d refreshes succeeded", wins)
	}
	// The losers were within the grace window: the session is alive.
	if _, err := k.ID.AuthenticateBearer(ctx, c.AccessToken); err != nil {
		t.Fatalf("session died: %v", err)
	}
}

func TestSessionTimeouts(t *testing.T) {
	k := identitytest.New(t, identity.Config{SessionIdle: time.Hour, SessionAbsolute: 3 * time.Hour, RememberIdle: 2 * time.Hour, RememberAbsolute: 5 * time.Hour})
	register(t, k, "ana@example.com")
	c := login(t, k, "ana@example.com", identity.KindCookie)
	if c.CookieMaxAge != 0 {
		t.Fatalf("non-remembered cookie has Max-Age %d", c.CookieMaxAge)
	}
	// Activity slides the idle timeout (150m > 1h idle) …
	for range 3 {
		k.Clock.Advance(50 * time.Minute)
		principal(t, k, c)
	}
	// … but never past the absolute one.
	k.Clock.Advance(50 * time.Minute)
	if _, err := k.ID.AuthenticateCookie(ctx, c.CookieValue); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("after absolute timeout = %v", err)
	}
	// Idle timeout without activity.
	c = login(t, k, "ana@example.com", identity.KindCookie)
	k.Clock.Advance(61 * time.Minute)
	if _, err := k.ID.AuthenticateCookie(ctx, c.CookieValue); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("after idle timeout = %v", err)
	}
	// Remember me: longer windows and a persistent cookie.
	r, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw, Remember: true, Kind: identity.KindCookie}, meta())
	if err != nil {
		t.Fatal(err)
	}
	if r.CookieMaxAge != int((5 * time.Hour).Seconds()) {
		t.Fatalf("remember Max-Age %d", r.CookieMaxAge)
	}
	k.Clock.Advance(90 * time.Minute)
	principal(t, k, r)
}

func TestLogoutAndLogoutAll(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	register(t, k, "ana@example.com")
	a := login(t, k, "ana@example.com", identity.KindToken)
	b := login(t, k, "ana@example.com", identity.KindCookie)
	c := login(t, k, "ana@example.com", identity.KindToken)

	pa := principal(t, k, a)
	if err := k.ID.Logout(ctx, pa, meta()); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.AuthenticateBearer(ctx, a.AccessToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("bearer after logout = %v", err)
	}
	if _, err := k.ID.Refresh(ctx, a.RefreshToken, meta()); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("refresh after logout = %v", err)
	}
	principal(t, k, b)

	pc := principal(t, k, c)
	n, err := k.ID.LogoutAll(ctx, pc, true, meta())
	if err != nil || n != 1 {
		t.Fatalf("LogoutAll keep = %d %v", n, err)
	}
	if _, err := k.ID.AuthenticateCookie(ctx, b.CookieValue); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("cookie after logout-all = %v", err)
	}
	principal(t, k, c)
	n, err = k.ID.LogoutAll(ctx, pc, false, meta())
	if err != nil || n != 1 {
		t.Fatalf("LogoutAll = %d %v", n, err)
	}
	if _, err := k.ID.AuthenticateBearer(ctx, c.AccessToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("current after logout-all = %v", err)
	}
}

func TestSessionsListAndRevoke(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	register(t, k, "ana@example.com")
	register(t, k, "bob@example.com")
	a1 := login(t, k, "ana@example.com", identity.KindCookie)
	k.Clock.Advance(time.Second)
	a2 := login(t, k, "ana@example.com", identity.KindToken)
	bob := login(t, k, "bob@example.com", identity.KindToken)
	p := principal(t, k, a1)
	list, err := k.ID.Sessions(ctx, p)
	if err != nil || len(list) != 2 || list[0].ID != a2.Session.ID {
		t.Fatalf("Sessions = %d %v", len(list), err)
	}
	// Another account's session is not found (no probing).
	if err := k.ID.RevokeSession(ctx, p, bob.Session.ID, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("revoke other's session = %v", err)
	}
	if err := k.ID.RevokeSession(ctx, p, a2.Session.ID, meta()); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.AuthenticateBearer(ctx, a2.AccessToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("revoked session still works: %v", err)
	}
	if err := k.ID.RevokeSession(ctx, p, a2.Session.ID, meta()); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("double revoke = %v", err)
	}
	list, _ = k.ID.Sessions(ctx, p)
	if len(list) != 1 {
		t.Fatalf("sessions after revoke: %d", len(list))
	}
}

func TestForgotAndResetPassword(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	register(t, k, "ana@example.com")
	s := login(t, k, "ana@example.com", identity.KindToken)
	if err := k.ID.ForgotPassword(ctx, "nobody@example.com"); err != nil {
		t.Fatalf("unknown address = %v", err)
	}
	if err := k.ID.ForgotPassword(ctx, "ANA@example.com"); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	tok := k.Mailer.Token("ana@example.com", identity.MailResetPassword)
	if tok == "" || len(k.Mailer.To("nobody@example.com")) != 0 {
		t.Fatal("reset mail")
	}
	// A weak password does not burn the token.
	if err := k.ID.ResetPassword(ctx, tok, "short", meta()); !errors.Is(err, identity.ErrWeakPassword) {
		t.Fatalf("weak reset = %v", err)
	}
	if err := k.ID.ResetPassword(ctx, tok, "a brand new passphrase", meta()); err != nil {
		t.Fatal(err)
	}
	if err := k.ID.ResetPassword(ctx, tok, "another new passphrase", meta()); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("token reused = %v", err)
	}
	if _, err := k.ID.AuthenticateBearer(ctx, s.AccessToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("session survived reset: %v", err)
	}
	if _, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw}, meta()); err == nil {
		t.Fatal("old password still works")
	}
	if _, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: "a brand new passphrase"}, meta()); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	if len(k.Mailer.To("ana@example.com", identity.MailPasswordChanged)) != 1 {
		t.Fatal("no password-changed alert")
	}
	// Expired link.
	_ = k.ID.ForgotPassword(ctx, "ana@example.com")
	k.ID.Flush()
	tok = k.Mailer.Token("ana@example.com", identity.MailResetPassword)
	k.Clock.Advance(61 * time.Minute)
	if err := k.ID.ResetPassword(ctx, tok, "yet another passphrase", meta()); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("expired token = %v", err)
	}
}

func TestResetVerifiesEmail(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	_ = k.ID.Register(ctx, identity.RegisterInput{Email: "a@x.com", Password: pw}, meta())
	_ = k.ID.ForgotPassword(ctx, "a@x.com")
	k.ID.Flush()
	if err := k.ID.ResetPassword(ctx, k.Mailer.Token("a@x.com", identity.MailResetPassword), "a brand new passphrase", meta()); err != nil {
		t.Fatal(err)
	}
	a, _ := k.ID.AccountByEmail(ctx, "a@x.com")
	if !a.EmailVerified() {
		t.Fatal("reset did not verify the address")
	}
}

func TestMailCapPerAddress(t *testing.T) {
	k := identitytest.New(t, identity.Config{MailPerAddress: 2})
	register(t, k, "ana@example.com")
	k.Mailer.Reset()
	for range 5 {
		if err := k.ID.ForgotPassword(ctx, "ana@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	k.ID.Flush()
	if n := len(k.Mailer.To("ana@example.com")); n != 2 {
		t.Fatalf("%d reset mails, want 2", n)
	}
}

func TestChangePassword(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	register(t, k, "ana@example.com")
	other := login(t, k, "ana@example.com", identity.KindToken)
	cur := login(t, k, "ana@example.com", identity.KindCookie)
	p := principal(t, k, cur)
	if _, err := k.ID.ChangePassword(ctx, p, "wrong password here", "a brand new passphrase", meta()); !errors.Is(err, identity.ErrInvalidCredentials) {
		t.Fatalf("wrong current = %v", err)
	}
	if _, err := k.ID.ChangePassword(ctx, p, pw, "short", meta()); !errors.Is(err, identity.ErrWeakPassword) {
		t.Fatalf("weak new = %v", err)
	}
	nc, err := k.ID.ChangePassword(ctx, p, pw, "a brand new passphrase", meta())
	if err != nil {
		t.Fatal(err)
	}
	if nc.Session.ID == cur.Session.ID || nc.Kind != identity.KindCookie || nc.CookieValue == "" {
		t.Fatalf("session not renewed: %+v", nc)
	}
	for _, old := range []*identity.Credentials{other, cur} {
		var err error
		if old.Kind == identity.KindCookie {
			_, err = k.ID.AuthenticateCookie(ctx, old.CookieValue)
		} else {
			_, err = k.ID.AuthenticateBearer(ctx, old.AccessToken)
		}
		if !errors.Is(err, identity.ErrSessionRevoked) {
			t.Fatalf("old session survived: %v", err)
		}
	}
	principal(t, k, nc)
	k.ID.Flush()
	if len(k.Mailer.To("ana@example.com", identity.MailPasswordChanged)) != 1 {
		t.Fatal("no alert")
	}
}

func TestSudoAndEmailChange(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	register(t, k, "ana@example.com")
	register(t, k, "taken@example.com")
	c := login(t, k, "ana@example.com", identity.KindToken)
	p := principal(t, k, c)
	// Login opens a 10-minute sudo window; after it, re-auth is required.
	k.Clock.Advance(11 * time.Minute)
	if err := k.ID.ChangeEmail(ctx, p, "new@example.com", meta()); !errors.Is(err, identity.ErrReauthRequired) {
		t.Fatalf("change without sudo = %v", err)
	}
	if _, err := k.ID.ConfirmPassword(ctx, p, "wrong password here", meta()); !errors.Is(err, identity.ErrInvalidCredentials) {
		t.Fatalf("bad confirm = %v", err)
	}
	until, err := k.ID.ConfirmPassword(ctx, p, pw, meta())
	if err != nil || !until.Equal(k.Clock.Now().Add(10*time.Minute)) {
		t.Fatalf("ConfirmPassword = %v %v", until, err)
	}
	// A taken address answers the same and sends nothing.
	k.Mailer.Reset()
	if err := k.ID.ChangeEmail(ctx, p, "taken@example.com", meta()); err != nil {
		t.Fatalf("taken = %v", err)
	}
	if err := k.ID.ChangeEmail(ctx, p, "New@Example.com", meta()); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	if len(k.Mailer.To("taken@example.com")) != 0 {
		t.Fatal("mail sent to a taken address")
	}
	tok := k.Mailer.Token("new@example.com", identity.MailConfirmEmailChange)
	if tok == "" {
		t.Fatal("no confirmation mail")
	}
	if err := k.ID.ConfirmEmailChange(ctx, tok); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	if len(k.Mailer.To("ana@example.com", identity.MailEmailChanged)) != 1 {
		t.Fatal("old address not alerted")
	}
	a, _ := k.ID.AccountByEmail(ctx, "new@example.com")
	if a == nil || !a.EmailVerified() {
		t.Fatal("address not changed")
	}
	if _, err := k.ID.Login(ctx, identity.LoginInput{Email: "new@example.com", Password: pw}, meta()); err != nil {
		t.Fatal(err)
	}
	if err := k.ID.ConfirmEmailChange(ctx, tok); !errors.Is(err, identity.ErrTokenInvalid) {
		t.Fatalf("reused = %v", err)
	}
}

func TestEmailChangeRaceOnConfirm(t *testing.T) {
	k := identitytest.New(t, identity.Config{SkipEmailVerification: true})
	register(t, k, "ana@example.com")
	p := principal(t, k, login(t, k, "ana@example.com", identity.KindToken))
	_ = k.ID.ChangeEmail(ctx, p, "wanted@example.com", meta())
	k.ID.Flush()
	tok := k.Mailer.Token("wanted@example.com", identity.MailConfirmEmailChange)
	// Someone registers the address before the link is used.
	_ = k.ID.Register(ctx, identity.RegisterInput{Email: "wanted@example.com", Password: pw}, meta())
	if err := k.ID.ConfirmEmailChange(ctx, tok); !errors.Is(err, identity.ErrEmailTaken) {
		t.Fatalf("confirm onto a taken address = %v", err)
	}
	if a, _ := k.ID.AccountByEmail(ctx, "ana@example.com"); a == nil {
		t.Fatal("account lost its address")
	}
}

func TestUpdateMeAndMe(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	a := register(t, k, "ana@example.com")
	_ = k.Store.AssignRole(ctx, a.ID, "admin", "")
	p := principal(t, k, login(t, k, "ana@example.com", identity.KindCookie))
	if _, err := k.ID.UpdateMe(ctx, p, "  Ana Maria "); err != nil {
		t.Fatal(err)
	}
	acc, roles, err := k.ID.Me(ctx, p)
	if err != nil || acc.Name != "Ana Maria" || len(roles) != 1 || roles[0] != "admin" {
		t.Fatalf("Me = %+v %v %v", acc, roles, err)
	}
	if _, err := k.ID.UpdateMe(ctx, p, string(make([]byte, 101))); err == nil {
		t.Fatal("invalid name accepted")
	}
}

func TestDeleteAccount(t *testing.T) {
	var deleted string
	k := identitytest.New(t, identity.Config{}, identity.WithHooks(identity.Hooks{
		OnDeleteAccount: func(_ context.Context, a *identity.Account) error { deleted = a.ID; return nil },
	}))
	a := register(t, k, "ana@example.com")
	c := login(t, k, "ana@example.com", identity.KindToken)
	p := principal(t, k, c)
	if err := k.ID.DeleteAccount(ctx, p, "someone@else.com", meta()); !errors.Is(err, identity.ErrInvalidInput) {
		t.Fatalf("wrong confirmation = %v", err)
	}
	k.Clock.Advance(11 * time.Minute)
	if err := k.ID.DeleteAccount(ctx, p, "ana@example.com", meta()); !errors.Is(err, identity.ErrReauthRequired) {
		t.Fatalf("without sudo = %v", err)
	}
	if _, err := k.ID.ConfirmPassword(ctx, p, pw, meta()); err != nil {
		t.Fatal(err)
	}
	if err := k.ID.DeleteAccount(ctx, p, "ANA@example.com", meta()); err != nil {
		t.Fatal(err)
	}
	if deleted != a.ID {
		t.Fatal("OnDeleteAccount not called")
	}
	if _, err := k.ID.AccountByEmail(ctx, "ana@example.com"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatal("account still exists")
	}
	if _, err := k.ID.AuthenticateBearer(ctx, c.AccessToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("session survived deletion: %v", err)
	}
	// The address can register again.
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: pw}, meta()); err != nil {
		t.Fatal(err)
	}
}

func TestDisableRevokesSessions(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	a := register(t, k, "ana@example.com")
	c := login(t, k, "ana@example.com", identity.KindCookie)
	if err := k.ID.DisableAccount(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.AuthenticateCookie(ctx, c.CookieValue); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("disabled account session = %v", err)
	}
	if err := k.ID.DisableAccount(ctx, "missing"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("missing account = %v", err)
	}
}

func TestPasswordConfirmThrottle(t *testing.T) {
	k := identitytest.New(t, identity.Config{LoginMaxFailures: 2})
	register(t, k, "ana@example.com")
	p := principal(t, k, login(t, k, "ana@example.com", identity.KindToken))
	for range 2 {
		_, _ = k.ID.ConfirmPassword(ctx, p, "wrong password here", meta())
	}
	if _, err := k.ID.ConfirmPassword(ctx, p, pw, meta()); !errors.Is(err, identity.ErrTooManyAttempts) {
		t.Fatalf("stolen session brute force not throttled: %v", err)
	}
}

func TestMemoryStoreConformance(t *testing.T) {
	identitytest.StoreSuite(t, func(*testing.T) identity.Store { return identity.NewMemoryStore() })
}

func TestOnEventTxRunsInsideTheTransaction(t *testing.T) {
	var mu sync.Mutex
	var order []string
	inTx := map[identity.EventType]bool{}
	k := identitytest.New(t, identity.Config{}, identity.WithHooks(identity.Hooks{
		OnEventTx: func(ctx context.Context, e identity.Event) error {
			mu.Lock()
			defer mu.Unlock()
			inTx[e.Type] = domain.InTx(ctx)
			order = append(order, "tx:"+string(e.Type))
			if e.Type == identity.EventEmailVerified {
				return errors.New("outbox down")
			}
			return nil
		},
		OnEvent: func(_ context.Context, e identity.Event) {
			mu.Lock()
			order = append(order, "after:"+string(e.Type))
			mu.Unlock()
		},
	}))
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: pw, Name: "Ana"}, meta()); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	// An OnEventTx error is logged; the memory store keeps the change.
	if err := k.ID.VerifyEmail(ctx, k.Mailer.Token("ana@example.com", identity.MailVerifyEmail)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !inTx[identity.EventRegistered] || !inTx[identity.EventEmailVerified] {
		t.Fatalf("not in a transaction: %v", inTx)
	}
	if len(order) < 2 || order[0] != "tx:registered" || order[1] != "after:registered" {
		t.Fatalf("order = %v", order)
	}
}

func TestImportTOTPKeepsTheAuthenticatorWorking(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: pw}, meta()); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	if err := k.ID.VerifyEmail(ctx, k.Mailer.Token("ana@example.com", identity.MailVerifyEmail)); err != nil {
		t.Fatal(err)
	}
	a, err := k.ID.AccountByEmail(ctx, "ana@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := k.ID.ImportTOTP(ctx, a.ID, "not base32!", time.Time{}); !errors.Is(err, identity.ErrInvalidInput) {
		t.Fatalf("bad secret: %v", err)
	}
	if err := k.ID.ImportTOTP(ctx, "missing", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP", time.Time{}); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("unknown account: %v", err)
	}
	secret := "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
	if err := k.ID.ImportTOTP(ctx, a.ID, secret, time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	_, err = k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: pw, Kind: identity.KindToken}, meta())
	var ch *identity.MFAChallenge
	if !errors.As(err, &ch) {
		t.Fatalf("login after import: %v", err)
	}
	raw, _ := otp.DecodeSecret(secret)
	cr, err := k.ID.LoginMFA(ctx, ch.Challenge, otp.Code(raw, otp.Step(k.Clock.Now())), meta())
	if err != nil {
		t.Fatal(err)
	}
	if cr.Account.MFAEnabledAt == nil || cr.Account.MFAEnabledAt.Year() != 2025 {
		t.Fatalf("enabled at %v", cr.Account.MFAEnabledAt)
	}
}

// An administrator ends every session of an account: its tokens stop
// working at once, and it can sign in again.
func TestEndSessions(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	register(t, k, "ana@example.com")
	a := login(t, k, "ana@example.com", identity.KindToken)
	b := login(t, k, "ana@example.com", identity.KindToken)
	p := principal(t, k, a)
	if _, err := k.ID.EndSessions(ctx, "no-such-account", "demoted"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("unknown account: %v", err)
	}
	n, err := k.ID.EndSessions(ctx, p.AccountID, "demoted")
	if err != nil || n != 2 {
		t.Fatalf("EndSessions = %d %v", n, err)
	}
	for _, c := range []*identity.Credentials{a, b} {
		if _, err := k.ID.AuthenticateBearer(ctx, c.AccessToken); !errors.Is(err, identity.ErrSessionRevoked) {
			t.Fatalf("after EndSessions: %v", err)
		}
	}
	principal(t, k, login(t, k, "ana@example.com", identity.KindToken))
}

// Ending a tenant's sessions stops them there and keeps the account's
// sessions in other tenants.
func TestEndTenantSessions(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	register(t, k, "ana@example.com")
	a := login(t, k, "ana@example.com", identity.KindToken)
	b := login(t, k, "ana@example.com", identity.KindToken)
	p := principal(t, k, a)
	const t1, t2 = "tenant-1", "tenant-2"
	for _, tn := range []string{t1, t2} {
		if err := k.Store.AssignRole(ctx, p.AccountID, "member", tn); err != nil {
			t.Fatal(err)
		}
	}
	inA, err := k.ID.SwitchTenant(ctx, principal(t, k, a), t1, meta())
	if err != nil {
		t.Fatal(err)
	}
	inB, err := k.ID.SwitchTenant(ctx, principal(t, k, b), t2, meta())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.ID.EndTenantSessions(ctx, "", "", ""); !errors.Is(err, identity.ErrInvalidInput) {
		t.Fatalf("empty tenant: %v", err)
	}
	n, err := k.ID.EndTenantSessions(ctx, t1, p.AccountID, "")
	if err != nil || n != 1 {
		t.Fatalf("EndTenantSessions = %d %v", n, err)
	}
	if _, err := k.ID.AuthenticateBearer(ctx, inA.AccessToken); !errors.Is(err, identity.ErrSessionRevoked) {
		t.Fatalf("session in the tenant: %v", err)
	}
	if _, err := k.ID.AuthenticateBearer(ctx, inB.AccessToken); err != nil {
		t.Fatalf("session in another tenant: %v", err)
	}
}

// VerifyCredentials proves the password without a session and shares the
// login limiter.
func TestVerifyCredentials(t *testing.T) {
	k := identitytest.New(t, identity.Config{LoginMaxFailures: 3})
	register(t, k, "ana@example.com")
	a, err := k.ID.VerifyCredentials(ctx, " ANA@example.com ", pw, meta())
	if err != nil || a.Email != "ana@example.com" {
		t.Fatalf("VerifyCredentials = %+v %v", a, err)
	}
	if n, _ := k.Store.ListSessions(ctx, a.ID); len(n) != 0 {
		t.Fatalf("sessions started: %d", len(n))
	}
	for _, c := range []struct{ email, pw string }{{"ana@example.com", "wrong-password-1"}, {"nobody@example.com", pw}} {
		if _, err := k.ID.VerifyCredentials(ctx, c.email, c.pw, meta()); !errors.Is(err, identity.ErrInvalidCredentials) {
			t.Fatalf("%s: %v", c.email, err)
		}
	}
	for range 3 {
		_, _ = k.ID.VerifyCredentials(ctx, "ana@example.com", "wrong-password-1", meta())
	}
	if _, err := k.ID.VerifyCredentials(ctx, "ana@example.com", pw, meta()); err == nil {
		t.Fatal("limiter not shared")
	}
}
