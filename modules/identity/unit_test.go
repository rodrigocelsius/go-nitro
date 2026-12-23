package identity

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"golang.org/x/crypto/bcrypt"
)

func afterCommit(ctx context.Context, fn func()) {
	domain.AfterCommit(ctx, func(context.Context) { fn() })
}

func jwtTime(t time.Time) *jwt.NumericDate { return jwt.NewNumericDate(t) }

func TestNormalizeEmail(t *testing.T) {
	cases := map[string]string{
		"  Ana@Example.COM ":                "ana@example.com",
		"a.b+tag@sub.example.org":           "a.b+tag@sub.example.org",
		"":                                  "",
		"no-at-sign":                        "",
		"ana@localhost":                     "",
		"Ana <ana@example.com>":             "",
		"<ana@example.com>":                 "",
		"ana@example.com, b@x.com":          "",
		strings.Repeat("a", 250) + "@x.com": "",
	}
	for in, want := range cases {
		if got := NormalizeEmail(in); got != want {
			t.Errorf("NormalizeEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPasswordPolicy(t *testing.T) {
	p := PasswordPolicy{}
	p.applyDefaults()
	ctx := context.Background()
	ok := []string{"correct horse battery", "Tr0ub4dor&3xyz", "ação-çãõ-senha-longa", "  padded but long enough  "}
	for _, pw := range ok {
		if err := p.Check(ctx, pw, "ana@example.com", "Ana"); err != nil {
			t.Errorf("Check(%q) = %v, want nil", pw, err)
		}
	}
	bad := map[string]string{
		"short":                  "at least 12",
		strings.Repeat("x", 129): "at most 128",
		"aaaaaaaaaaaaaaaa":       "single character",
		"Password123456":         "common",
		"QWERTYUIOP123":          "common",
		"ana@example.com":        "email",
		"Ana Maria Souza":        "name",
		"line\nbreak-password":   "invalid",
		string([]byte{0xff, 0xfe, 'a'}) + "aaaaaaaaaaaa": "invalid",
	}
	for pw, frag := range bad {
		err := p.Check(ctx, pw, "ana@example.com", "Ana Maria Souza")
		if !errors.Is(err, ErrWeakPassword) || !strings.Contains(err.Error(), frag) {
			t.Errorf("Check(%q) = %v, want WEAK_PASSWORD mentioning %q", pw, err, frag)
		}
	}
	// Composition rules do not exist: lower-case letters only is fine.
	if err := p.Check(ctx, "onlylowercaseletters", "", ""); err != nil {
		t.Errorf("composition rule applied: %v", err)
	}
	p.ContextWords = []string{"AcmeCorporation"}
	if err := p.Check(ctx, "acmecorporation", "", ""); !errors.Is(err, ErrWeakPassword) {
		t.Errorf("context word accepted: %v", err)
	}
	p.Breached = func(context.Context, string) (bool, error) { return true, nil }
	if err := p.Check(ctx, "a perfectly long passphrase", "", ""); !errors.Is(err, ErrWeakPassword) {
		t.Errorf("breached password accepted: %v", err)
	}
	p.Breached = func(context.Context, string) (bool, error) { return false, errors.New("offline") }
	if err := p.Check(ctx, "a perfectly long passphrase", "", ""); err != nil {
		t.Errorf("breach check failure must not block: %v", err)
	}
}

func TestArgon2idHashVerify(t *testing.T) {
	h := &Argon2id{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	enc, err := h.Hash("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("unexpected encoding %q", enc)
	}
	if ok, rehash, err := h.Verify("correct horse battery", enc); !ok || rehash || err != nil {
		t.Fatalf("Verify = %v %v %v", ok, rehash, err)
	}
	if ok, _, err := h.Verify("wrong", enc); ok || err != nil {
		t.Fatalf("wrong password: %v %v", ok, err)
	}
	enc2, _ := h.Hash("correct horse battery")
	if enc == enc2 {
		t.Fatal("salt not random")
	}
	stronger := &Argon2id{Memory: 128, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	if ok, rehash, _ := stronger.Verify("correct horse battery", enc); !ok || !rehash {
		t.Fatalf("weaker params must need rehash: ok=%v rehash=%v", ok, rehash)
	}
	for _, bad := range []string{"", "plain", "$argon2id$v=19$m=64,t=1,p=1$!!$!!", "$argon2id$v=18$m=64,t=1,p=1$c2FsdA$aGFzaA", "$argon2id$v=19$m=99999999,t=1,p=1$c2FsdA$aGFzaA"} {
		if ok, _, err := h.Verify("x", bad); ok || !errors.Is(err, errMalformedHash) {
			t.Errorf("Verify(%q) = %v %v, want malformed", bad, ok, err)
		}
	}
}

func TestLegacyBcryptVerifiesAndNeedsRehash(t *testing.T) {
	b, err := bcrypt.GenerateFromPassword([]byte("legacy password 1"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	h := DefaultArgon2id()
	if ok, rehash, err := h.Verify("legacy password 1", string(b)); !ok || !rehash || err != nil {
		t.Fatalf("bcrypt verify = %v %v %v", ok, rehash, err)
	}
	if ok, _, err := h.Verify("other", string(b)); ok || err != nil {
		t.Fatalf("bcrypt wrong password = %v %v", ok, err)
	}
}

func TestTokensAndSessionTokens(t *testing.T) {
	a, b := randomToken(), randomToken()
	if a == b || !validTokenShape(a) {
		t.Fatalf("randomToken: %q %q", a, b)
	}
	if hashSecret(a) == a || len(hashSecret(a)) != 64 || !equalHash(hashSecret(a), hashSecret(a)) || equalHash("", "") {
		t.Fatal("hashSecret/equalHash")
	}
	sid, sec, ok := splitSessionToken(sessionToken("0190-abc", a))
	if !ok || sid != "0190-abc" || sec != a {
		t.Fatalf("split = %q %q %v", sid, sec, ok)
	}
	for _, bad := range []string{"", "nodot", ".x", "sid." + a[:42], "sid." + a + "x", "sid." + strings.Repeat("!", 43), strings.Repeat("s", 65) + "." + a} {
		if _, _, ok := splitSessionToken(bad); ok {
			t.Errorf("splitSessionToken(%q) accepted", bad)
		}
	}
}

func TestMemoryLimiter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newMemoryLimiter(func() time.Time { return now })
	ctx := context.Background()
	for i := range 3 {
		if ok, _, _ := l.Allow(ctx, "k", 3, time.Minute); !ok {
			t.Fatalf("hit %d refused", i)
		}
	}
	if ex, _, _ := l.Exceeded(ctx, "k", 3); !ex {
		t.Fatal("Exceeded false after limit")
	}
	ok, retry, _ := l.Allow(ctx, "k", 3, time.Minute)
	if ok || retry != time.Minute {
		t.Fatalf("over limit: ok=%v retry=%v", ok, retry)
	}
	now = now.Add(time.Minute)
	if ok, _, _ := l.Allow(ctx, "k", 3, time.Minute); !ok {
		t.Fatal("new window refused")
	}
	_ = l.Reset(ctx, "k")
	if ex, _, _ := l.Exceeded(ctx, "k", 1); ex {
		t.Fatal("Reset did not forget")
	}
	now = now.Add(2 * sweepEvery)
	_, _, _ = l.Allow(ctx, "other", 1, time.Second)
	if len(l.windows) != 1 {
		t.Fatalf("sweep left %d windows", len(l.windows))
	}
}

func TestMemoryStoreTxRollsBack(t *testing.T) {
	m := NewMemoryStore()
	ctx := context.Background()
	now := time.Now()
	keep := &Account{ID: "keep", Email: "keep@x.com", Status: StatusActive}
	if err := m.CreateAccount(ctx, keep); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err := m.InTx(ctx, func(ctx context.Context) error {
		if err := m.CreateAccount(ctx, &Account{ID: "new", Email: "new@x.com"}); err != nil {
			return err
		}
		k, _ := m.AccountByID(ctx, "keep")
		k.Email = "renamed@x.com"
		if err := m.UpdateAccount(ctx, k); err != nil {
			return err
		}
		if err := m.CreateSession(ctx, &Session{ID: "s1", AccountID: "keep"}); err != nil {
			return err
		}
		if err := m.AssignRole(ctx, "keep", "admin", ""); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("InTx = %v", err)
	}
	if _, err := m.AccountByID(ctx, "new"); !errors.Is(err, ErrRecordNotFound) {
		t.Error("created account survived rollback")
	}
	if a, _ := m.AccountByEmail(ctx, "keep@x.com"); a == nil || a.AuthzVersion != 0 {
		t.Errorf("update survived rollback: %+v", a)
	}
	if _, err := m.AccountByEmail(ctx, "renamed@x.com"); !errors.Is(err, ErrRecordNotFound) {
		t.Error("email index not restored")
	}
	if _, err := m.SessionByID(ctx, "s1"); !errors.Is(err, ErrRecordNotFound) {
		t.Error("session survived rollback")
	}
	if roles, _ := m.RolesOf(ctx, "keep", ""); len(roles) != 0 {
		t.Errorf("role survived rollback: %v", roles)
	}

	// Commit runs AfterCommit callbacks; rollback does not.
	ran := false
	_ = m.InTx(ctx, func(ctx context.Context) error {
		afterCommit(ctx, func() { ran = true })
		return nil
	})
	if !ran {
		t.Error("AfterCommit did not run on commit")
	}
	ran = false
	_ = m.InTx(ctx, func(ctx context.Context) error {
		afterCommit(ctx, func() { ran = true })
		return boom
	})
	if ran {
		t.Error("AfterCommit ran on rollback")
	}
	_ = now
}

func TestMemoryStoreTokensAndSessions(t *testing.T) {
	m := NewMemoryStore()
	ctx := context.Background()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := &Token{ID: "t1", AccountID: "a", Purpose: PurposeResetPassword, Hash: "h1", ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	t2 := &Token{ID: "t2", AccountID: "a", Purpose: PurposeResetPassword, Hash: "h2", ExpiresAt: now.Add(time.Hour), CreatedAt: now}
	_ = m.CreateToken(ctx, t1)
	_ = m.CreateToken(ctx, t2)
	if _, err := m.ConsumeToken(ctx, PurposeResetPassword, "h1", now); !errors.Is(err, ErrRecordNotFound) {
		t.Error("older token still valid after a new one")
	}
	if _, err := m.ConsumeToken(ctx, PurposeVerifyEmail, "h2", now); !errors.Is(err, ErrRecordNotFound) {
		t.Error("token valid for another purpose")
	}
	if _, err := m.ConsumeToken(ctx, PurposeResetPassword, "h2", now.Add(time.Hour)); !errors.Is(err, ErrRecordNotFound) {
		t.Error("expired token accepted")
	}

	// Concurrent consumption: exactly one winner.
	_ = m.CreateToken(ctx, &Token{ID: "t3", AccountID: "b", Purpose: PurposeVerifyEmail, Hash: "h3", ExpiresAt: now.Add(time.Hour), CreatedAt: now})
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.ConsumeToken(ctx, PurposeVerifyEmail, "h3", now); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("token consumed %d times", wins)
	}

	s := &Session{ID: "s", AccountID: "a"}
	_ = m.CreateSession(ctx, s)
	stale := s.clone()
	s.IP = "1"
	if err := m.UpdateSession(ctx, s); err != nil || s.Version != 2 {
		t.Fatalf("UpdateSession = %v, version %d", err, s.Version)
	}
	if err := m.UpdateSession(ctx, stale); !errors.Is(err, ErrStaleSession) {
		t.Fatalf("stale update = %v", err)
	}
}

func TestSignerVerifier(t *testing.T) {
	for _, alg := range []string{AlgEdDSA, AlgHS256} {
		cfg := Config{Secret: strings.Repeat("s", 32), SigningAlg: alg}
		cfg.applyDefaults()
		s, err := newSigner(&cfg)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		c := &AccessClaims{SID: "sid", Email: "a@x.com", Roles: []string{"admin"}}
		c.Subject = "acc"
		c.IssuedAt = jwtTime(now)
		c.ExpiresAt = jwtTime(now.Add(time.Minute))
		tok, err := s.sign(c)
		if err != nil {
			t.Fatal(err)
		}
		v := s.verifier()
		got, err := v.Verify(tok)
		if err != nil || got.Subject != "acc" || got.SID != "sid" {
			t.Fatalf("%s: Verify = %+v %v", alg, got, err)
		}
		dc, err := v.ValidateToken(context.Background(), tok)
		if err != nil || dc.UserID != "acc" || !dc.HasRole("admin") {
			t.Fatalf("%s: ValidateToken = %+v %v", alg, dc, err)
		}
		// Tampered payload, other issuer, expired.
		parts := strings.Split(tok, ".")
		if _, err := v.Verify(parts[0] + "." + parts[1] + "x." + parts[2]); err == nil {
			t.Errorf("%s: tampered token accepted", alg)
		}
		other := *v
		other.issuer = "someone-else"
		if _, err := other.Verify(tok); err == nil {
			t.Errorf("%s: wrong issuer accepted", alg)
		}
		later := *v
		later.now = func() time.Time { return now.Add(2 * time.Minute) }
		if _, err := later.Verify(tok); err == nil {
			t.Errorf("%s: expired token accepted", alg)
		}
	}

	// A verifier built from the JWKS document accepts EdDSA tokens.
	cfg := Config{Secret: strings.Repeat("s", 32)}
	cfg.applyDefaults()
	s, _ := newSigner(&cfg)
	doc, _ := s.jwks()
	v, err := NewVerifier(VerifierConfig{JWKS: doc})
	if err != nil {
		t.Fatal(err)
	}
	c := &AccessClaims{SID: "sid"}
	c.Subject = "acc"
	c.ExpiresAt = jwtTime(time.Now().Add(time.Minute))
	tok, _ := s.sign(c)
	if _, err := v.Verify(tok); err != nil {
		t.Fatalf("JWKS verifier: %v", err)
	}
	if _, err := v.GenerateAccessToken(context.Background(), nil); err == nil {
		t.Error("verifier issued a token")
	}
	// The none algorithm is refused.
	if _, err := v.Verify("eyJhbGciOiJub25lIn0.eyJzdWIiOiJhY2MiLCJzaWQiOiJzaWQiLCJ0eXAiOiJhY2Nlc3MifQ."); err == nil {
		t.Error("alg none accepted")
	}
}

func TestConfigValidate(t *testing.T) {
	bad := []Config{
		{Secret: "short"},
		{Secret: strings.Repeat("s", 32), SigningAlg: "RS256"},
		{Secret: strings.Repeat("s", 32), AppURL: "app.example.com"},
		{Secret: strings.Repeat("s", 32), TrustedOrigins: []string{"https://x.com/path"}},
		{Secret: strings.Repeat("s", 32), SessionIdle: 2 * time.Hour, SessionAbsolute: time.Hour},
	}
	for i, c := range bad {
		if _, err := New(c); err == nil {
			t.Errorf("config %d accepted", i)
		}
	}
	id, err := New(Config{Secret: strings.Repeat("s", 32)})
	if err != nil {
		t.Fatal(err)
	}
	c := id.Config()
	if c.AccessTTL != 15*time.Minute || c.SessionIdle != 168*time.Hour || c.SessionAbsolute != 720*time.Hour ||
		c.SudoTTL != 10*time.Minute || c.Password.MinLength != 12 || c.Password.MaxLength != 128 ||
		c.SigningAlg != AlgEdDSA || c.LoginMaxFailures != 10 || c.ResetPasswordTTL != time.Hour || c.VerifyEmailTTL != 48*time.Hour {
		t.Errorf("defaults changed: %+v", c)
	}
}

func TestMailTemplates(t *testing.T) {
	for _, loc := range []string{"en", "pt-BR"} {
		for _, kind := range []string{MailVerifyEmail, MailAccountExists, MailResetPassword, MailPasswordChanged, MailConfirmEmailChange, MailEmailChanged, MailAccountDeleted} {
			m, err := renderMail(mailTemplates, loc, kind, mailData{App: "Shop", Name: "Ana", Email: "a@x.com", NewEmail: "b@x.com", Link: "https://x/l?token=t"})
			if err != nil || m.Subject == "" || m.Text == "" || m.To != "a@x.com" {
				t.Errorf("%s/%s: %+v %v", loc, kind, m, err)
			}
		}
	}
	m, _ := renderMail(mailTemplates, "pt", MailVerifyEmail, mailData{Link: "L"})
	if !strings.Contains(m.Subject, "Confirme") {
		t.Errorf("pt did not fall back to pt-BR? %q", m.Subject)
	}
	m, _ = renderMail(mailTemplates, "fr-FR", MailVerifyEmail, mailData{Link: "L"})
	if !strings.Contains(m.Subject, "Confirm your") {
		t.Errorf("unknown locale did not fall back to en: %q", m.Subject)
	}
}

func TestSealBindsAccountAndPurpose(t *testing.T) {
	id, err := New(Config{Secret: strings.Repeat("k", 32), AppURL: "https://app.test", Development: true})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := id.seal("mfa-totp", "acct-1", []byte("totp secret"))
	if err != nil || !strings.HasPrefix(sealed, "v1.") || strings.Contains(sealed, "totp secret") {
		t.Fatalf("seal = %q, %v", sealed, err)
	}
	if got, err := id.open("mfa-totp", "acct-1", sealed); err != nil || string(got) != "totp secret" {
		t.Fatalf("open = %q, %v", got, err)
	}
	other, _ := New(Config{Secret: strings.Repeat("z", 32), AppURL: "https://app.test", Development: true})
	for name, fn := range map[string]func() ([]byte, error){
		"other account": func() ([]byte, error) { return id.open("mfa-totp", "acct-2", sealed) },
		"other purpose": func() ([]byte, error) { return id.open("mfa-setup", "acct-1", sealed) },
		"other secret":  func() ([]byte, error) { return other.open("mfa-totp", "acct-1", sealed) },
		"tampered":      func() ([]byte, error) { return id.open("mfa-totp", "acct-1", sealed[:len(sealed)-2]+"AA") },
		"no prefix":     func() ([]byte, error) { return id.open("mfa-totp", "acct-1", sealed[3:]) },
		"too short":     func() ([]byte, error) { return id.open("mfa-totp", "acct-1", "v1.AAAA") },
		"not base64":    func() ([]byte, error) { return id.open("mfa-totp", "acct-1", "v1.***") },
	} {
		if _, err := fn(); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	if id.recoveryHash("abcde-fghjk") == other.recoveryHash("abcde-fghjk") || len(id.recoveryHash("x")) != 64 {
		t.Fatal("recovery hash is not keyed")
	}
}

// TestArgon2idConcurrencyCap: a hash waits while Concurrency hashes run,
// so a burst of logins cannot multiply the memory without bound.
func TestArgon2idConcurrencyCap(t *testing.T) {
	h := &Argon2id{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32, Concurrency: 1}
	if _, err := h.Hash("warm-up"); err != nil {
		t.Fatal(err)
	}
	h.sem <- struct{}{} // one hash "running"
	done := make(chan struct{})
	go func() { _, _ = h.Hash("pw"); close(done) }()
	select {
	case <-done:
		t.Fatal("hash ran over the cap")
	case <-time.After(100 * time.Millisecond):
	}
	<-h.sem
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("hash never ran")
	}
}
