package identity_test

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
)

// emailLogin asks for a sign-in e-mail and returns its link token and code.
func emailLogin(t *testing.T, s *server, c *identitytest.Client, addr string) (string, string) {
	t.Helper()
	if r := c.Do("POST", "/auth/login/email", map[string]any{"email": addr}); r.Status != 202 {
		t.Fatalf("request: %d %s", r.Status, r.Raw)
	}
	s.k.ID.Flush()
	msgs := s.k.Mailer.To(addr, identity.MailLoginLink)
	if len(msgs) == 0 {
		t.Fatal("no login mail")
	}
	m := msgs[len(msgs)-1]
	if len(m.Code) != 6 || !strings.Contains(m.Text, m.Code) || !strings.Contains(m.Text, m.Link) ||
		!strings.HasPrefix(m.Link, "https://app.test/login/email?token=") {
		t.Fatalf("mail: %+v", m)
	}
	return s.k.Mailer.Token(addr, identity.MailLoginLink), m.Code
}

func amrOf(r *identitytest.Response) []any {
	sess, _ := r.Body["session"].(map[string]any)
	amr, _ := sess["amr"].([]any)
	return amr
}

func TestEmailLoginDisabledByDefault(t *testing.T) {
	s := newServer(t, identity.Config{Development: true})
	c := identitytest.NewClient(t, s.url)
	if r := c.Do("POST", "/auth/login/email", map[string]any{"email": "ana@example.com"}); r.Status != 404 {
		t.Fatalf("route without EmailLogin: %d", r.Status)
	}
}

func TestEmailLoginFlow(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, EmailLogin: true, MailPerAddress: 50})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")

	// Unknown address: same answer, no mail.
	if r := c.Do("POST", "/auth/login/email", map[string]any{"email": "nobody@example.com"}); r.Status != 202 {
		t.Fatalf("unknown: %d", r.Status)
	}
	s.k.ID.Flush()
	if len(s.k.Mailer.To("nobody@example.com")) != 0 {
		t.Fatal("mail to unknown address")
	}

	// The link signs in once, with amr "email", and voids the code.
	link, code := emailLogin(t, s, c, "ana@example.com")
	r := c.Do("POST", "/auth/login/email/verify", map[string]any{"token": link, "mode": "token"})
	if r.Status != 200 || r.Str("access_token") == "" || !slices.Equal(amrOf(r), []any{"email"}) {
		t.Fatalf("link: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("GET", "/api/whoami", nil, bearerOf(r)...); r.Status != 200 || r.Str("email") != "ana@example.com" {
		t.Fatalf("whoami: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"token": link, "mode": "token"}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("link reused: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"email": "ana@example.com", "code": code, "mode": "token"}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("code after link: %d %s", r.Status, r.Raw)
	}

	// The code signs in (any case of the address) and voids the link.
	link, code = emailLogin(t, s, c, "ana@example.com")
	r = c.Do("POST", "/auth/login/email/verify", map[string]any{"email": "ANA@example.com", "code": code, "mode": "token"})
	if r.Status != 200 || !slices.Equal(amrOf(r), []any{"email"}) {
		t.Fatalf("code: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"token": link, "mode": "token"}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("link after code: %d %s", r.Status, r.Raw)
	}

	// A new e-mail replaces the previous link and code.
	oldLink, oldCode := emailLogin(t, s, c, "ana@example.com")
	newLink, newCode := emailLogin(t, s, c, "ana@example.com")
	if oldCode != newCode {
		if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"email": "ana@example.com", "code": oldCode, "mode": "token"}); r.Status == 200 {
			t.Fatal("old code still works")
		}
	}
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"token": oldLink, "mode": "token"}); r.Status == 200 {
		t.Fatal("old link still works")
	}

	// Expiry.
	s.k.Clock.Advance(16 * time.Minute)
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"token": newLink, "mode": "token"}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("expired link: %d %s", r.Status, r.Raw)
	}
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"email": "ana@example.com", "code": newCode, "mode": "token"}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("expired code: %d %s", r.Status, r.Raw)
	}

	// Malformed input never reaches the store.
	for _, in := range []map[string]any{
		{"email": "ana@example.com", "code": "12345"}, {"email": "ana@example.com", "code": "12345a"},
		{"email": "", "code": "123456"}, {"token": "short"}, {},
	} {
		if r := c.Do("POST", "/auth/login/email/verify", in); r.Code() != "TOKEN_INVALID" {
			t.Fatalf("%v: %d %s", in, r.Status, r.Raw)
		}
	}
}

func TestEmailLoginCodeAttempts(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, EmailLogin: true, MailPerAddress: 50})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	_, code := emailLogin(t, s, c, "ana@example.com")
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 0; i < 5; i++ {
		if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"email": "ana@example.com", "code": wrong}); r.Code() != "TOKEN_INVALID" {
			t.Fatalf("attempt %d: %d %s", i, r.Status, r.Raw)
		}
	}
	// Out of attempts: the right code no longer works.
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"email": "ana@example.com", "code": code}); r.Status != 429 {
		t.Fatalf("after 5 failures: %d %s", r.Status, r.Raw)
	}
	// A new e-mail is a new challenge with its own attempts.
	_, code = emailLogin(t, s, c, "ana@example.com")
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"email": "ana@example.com", "code": code, "mode": "token"}); r.Status != 200 {
		t.Fatalf("new challenge: %d %s", r.Status, r.Raw)
	}
	// Unknown addresses count the same way (no enumeration by 429).
	for i := 0; i < 5; i++ {
		c.Do("POST", "/auth/login/email/verify", map[string]any{"email": "nobody@example.com", "code": wrong})
	}
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"email": "nobody@example.com", "code": wrong}); r.Status != 429 {
		t.Fatalf("unknown address: %d", r.Status)
	}
}

func TestEmailLoginRespectsMFA(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, EmailLogin: true, MailPerAddress: 50})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	first := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"})
	secret, _ := enableTOTP(t, s, c, bearerOf(first))

	link, _ := emailLogin(t, s, c, "ana@example.com")
	r := c.Do("POST", "/auth/login/email/verify", map[string]any{"token": link, "mode": "token"})
	if r.Status != 401 || r.Code() != "MFA_REQUIRED" || r.Str("challenge") == "" {
		t.Fatalf("link with MFA on: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/auth/login/mfa", map[string]any{"challenge": r.Str("challenge"), "code": identitytest.TOTPCode(t, secret, s.k.Clock.Now())})
	if r.Status != 200 || !slices.Equal(amrOf(r), []any{"email", "otp"}) {
		t.Fatalf("second factor: %d %s", r.Status, r.Raw)
	}
}

func TestEmailLoginUnverifiedAccount(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, EmailLogin: true})
	c := identitytest.NewClient(t, s.url)
	// Someone registers the address with their password and never verifies.
	if r := c.Do("POST", "/auth/register", map[string]any{"email": "ana@example.com", "password": pw}); r.Status != 202 {
		t.Fatalf("register: %d", r.Status)
	}
	link, _ := emailLogin(t, s, c, "ana@example.com")
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"token": link, "mode": "token"}); r.Status != 200 {
		t.Fatalf("link: %d %s", r.Status, r.Raw)
	}
	// The owner proved the address; the unproven password is gone.
	if r := c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": pw, "mode": "token"}); r.Code() != "INVALID_CREDENTIALS" {
		t.Fatalf("pre-hijack password still works: %d %s", r.Status, r.Raw)
	}
	r := c.Do("POST", "/auth/login/email", map[string]any{"email": "ana@example.com"})
	if r.Status != 202 {
		t.Fatal(r.Status)
	}
}

func TestEmailLoginCookieIsSameOrigin(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, EmailLogin: true, TrustedOrigins: []string{"https://app.example.com"}})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	link, _ := emailLogin(t, s, c, "ana@example.com")
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"token": link, "mode": "cookie"}, "Origin", "https://evil.example"); r.Code() != "CROSS_ORIGIN_REJECTED" {
		t.Fatalf("cross-origin cookie login: %d %s", r.Status, r.Raw)
	}
	// Refused before the link was spent.
	if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"token": link, "mode": "cookie"}, "Origin", "https://app.example.com"); r.Status != 200 {
		t.Fatalf("same-origin cookie login: %d %s", r.Status, r.Raw)
	}
}

func TestEmailLoginLinkConcurrent(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, EmailLogin: true})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	link, _ := emailLogin(t, s, c, "ana@example.com")
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := c.Do("POST", "/auth/login/email/verify", map[string]any{"token": link, "mode": "token"}); r.Status == 200 {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("%d sign-ins with one link", ok.Load())
	}
}
