package identity_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

func TestHTTPRecoveryFlows(t *testing.T) {
	s := newServer(t, identity.Config{Development: true, IPRateLimit: -1})
	c := identitytest.NewClient(t, s.url)
	s.signUp(t, c, "ana@example.com")
	c.Headers["Sec-Fetch-Site"] = "same-origin"

	// Resend for an unverified account sends a link.
	c.Do("POST", "/auth/register", map[string]any{"email": "bob@example.com", "password": pw})
	s.k.Mailer.Reset()
	if r := c.Do("POST", "/auth/verify-email/resend", map[string]any{"email": "bob@example.com"}); r.Status != 202 {
		t.Fatalf("resend: %d", r.Status)
	}
	s.k.ID.Flush()
	if s.k.Mailer.Token("bob@example.com", identity.MailVerifyEmail) == "" {
		t.Fatal("no resent link")
	}

	// Forgot + reset.
	c.Do("POST", "/auth/password/forgot", map[string]any{"email": "ana@example.com"})
	s.k.ID.Flush()
	tok := s.k.Mailer.Token("ana@example.com", identity.MailResetPassword)
	r := c.Do("POST", "/auth/password/reset", map[string]any{"token": tok, "password": "a brand new passphrase"})
	if r.Status != 200 {
		t.Fatalf("reset: %d %s", r.Status, r.Raw)
	}
	if r = c.Do("POST", "/auth/password/reset", map[string]any{"token": tok, "password": "a brand new passphrase"}); r.Code() != "TOKEN_INVALID" {
		t.Fatalf("reset reuse: %d %s", r.Status, r.Raw)
	}
	r = c.Do("POST", "/auth/login", map[string]any{"email": "ana@example.com", "password": "a brand new passphrase"})
	if r.Status != 200 {
		t.Fatalf("login: %d", r.Status)
	}
	// PATCH without fields answers the account unchanged.
	if r = c.Do("PATCH", "/auth/me", map[string]any{}); r.Status != 200 {
		t.Fatalf("empty patch: %d %s", r.Status, r.Raw)
	}
	// E-mail change confirmed through the API.
	c.Do("POST", "/auth/email/change", map[string]any{"email": "ana2@example.com"})
	s.k.ID.Flush()
	r = c.Do("POST", "/auth/email/confirm", map[string]any{"token": s.k.Mailer.Token("ana2@example.com", identity.MailConfirmEmailChange)})
	if r.Status != 200 {
		t.Fatalf("email confirm: %d %s", r.Status, r.Raw)
	}
	// Logout everywhere clears the cookie.
	r = c.Do("POST", "/auth/logout-all", map[string]any{"keep_current": false})
	if r.Status != 200 || r.Body["revoked"] != float64(1) {
		t.Fatalf("logout-all: %d %s", r.Status, r.Raw)
	}
	if r = c.Do("GET", "/auth/me", nil); r.Status != 401 {
		t.Fatalf("after logout-all: %d", r.Status)
	}
}

func TestOptionsAndHelpers(t *testing.T) {
	var buf bytes.Buffer
	lg := slog.New(slog.NewTextHandler(&buf, nil))
	id := identity.MustNew(identity.Config{Secret: identitytest.Secret, AppName: "Shop", Locale: "pt-BR"},
		identity.WithLogger(lg),
		identity.WithLimiter(identity.NewMemoryLimiter()),
		identity.WithHasher(identitytest.FastHasher()),
		identity.WithMailTemplate("pt-BR", identity.MailVerifyEmail, "Bem-vindo ao {{.App}}", "Link: {{.Link}}"),
	)
	if err := id.Register(ctx, identity.RegisterInput{Email: "a@x.com", Password: pw}, identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	id.Flush()
	// LogMailer (the default) logs the custom template's subject and link.
	if out := buf.String(); !strings.Contains(out, "Bem-vindo ao Shop") || !strings.Contains(out, "token=") {
		t.Fatalf("log mailer output: %s", out)
	}
	if id.Store() == nil || id.Verifier() == nil {
		t.Fatal("accessors")
	}
	a, _ := id.AccountByEmail(ctx, "a@x.com")
	if byID, err := id.AccountByID(ctx, a.ID); err != nil || byID.Email != "a@x.com" {
		t.Fatalf("AccountByID: %v %v", byID, err)
	}
	if _, err := id.AccountByID(ctx, "missing"); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("AccountByID missing: %v", err)
	}
	_ = id.Store().AssignRole(ctx, a.ID, "admin", "t1")
	_ = id.Store().AssignRole(ctx, a.ID, "viewer", "")
	if roles, _ := id.Store().RolesOf(ctx, a.ID, "t1"); len(roles) != 2 {
		t.Fatalf("tenant roles: %v", roles)
	}
	if roles, _ := id.Store().RolesOf(ctx, a.ID, ""); len(roles) != 1 {
		t.Fatalf("global roles: %v", roles)
	}
	_ = id.Store().UnassignRole(ctx, a.ID, "admin", "t1")
	b, _ := id.AccountByEmail(ctx, "a@x.com")
	if roles, _ := id.Store().RolesOf(ctx, a.ID, "t1"); len(roles) != 1 || b.AuthzVersion != 3 {
		t.Fatalf("unassign: %v azv=%d", roles, b.AuthzVersion)
	}

	defer func() {
		if recover() == nil {
			t.Error("MustNew accepted an invalid config")
		}
	}()
	identity.MustNew(identity.Config{})
}

func TestExplicitSigningKeyAndHS256Verifier(t *testing.T) {
	seed := bytes.Repeat([]byte{7}, ed25519.SeedSize)
	k := identitytest.New(t, identity.Config{SigningKey: base64.StdEncoding.EncodeToString(seed), SkipEmailVerification: true})
	doc, _ := k.ID.JWKS()
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	if !strings.Contains(string(doc), base64.RawURLEncoding.EncodeToString(pub)) {
		t.Fatalf("JWKS does not publish the configured key: %s", doc)
	}
	if _, err := identity.New(identity.Config{Secret: identitytest.Secret, SigningKey: "bad"}); err == nil {
		t.Fatal("bad SigningKey accepted")
	}

	hk := identitytest.New(t, identity.Config{SigningAlg: identity.AlgHS256, SkipEmailVerification: true})
	_ = hk.ID.Register(ctx, identity.RegisterInput{Email: "a@x.com", Password: pw}, identity.Meta{})
	c, err := hk.ID.Login(ctx, identity.LoginInput{Email: "a@x.com", Password: pw}, identity.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	v, err := identity.NewVerifier(identity.VerifierConfig{Secret: identitytest.Secret, Now: hk.Clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(c.AccessToken); err != nil {
		t.Fatalf("HS256 verifier: %v", err)
	}
	if _, err := identity.NewVerifier(identity.VerifierConfig{}); err == nil {
		t.Fatal("verifier without keys accepted")
	}
	for _, fn := range []func() error{
		func() error { _, err := v.GenerateRefreshToken(ctx, nil); return err },
		func() error { _, err := v.RefreshToken(ctx, ""); return err },
		func() error { return v.RevokeToken(ctx, "") },
	} {
		if fn() == nil {
			t.Error("verifier performed an issuer operation")
		}
	}
	// HS256 publishes no public keys and mounts no JWKS route.
	if doc, _ := hk.ID.JWKS(); string(doc) != `{"keys":[]}` {
		t.Fatalf("HS256 JWKS: %s", doc)
	}
}

func TestPrincipalFromContextInHandlers(t *testing.T) {
	k := identitytest.New(t, identity.Config{Development: true, SkipEmailVerification: true})
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.ID.Mount(app, "auth")
	var seen string
	useCase := func(ctx context.Context) { seen = identity.PrincipalFromContext(ctx).Email }
	app.Get("/x", func(c *nitro.Ctx) error { useCase(c.Context()); return c.NoContent() }, k.ID.Middleware())
	c := identitytest.NewClient(t, identitytest.Serve(t, app))
	_ = k.ID.Register(ctx, identity.RegisterInput{Email: "a@x.com", Password: pw}, identity.Meta{})
	tok := c.Do("POST", "/auth/login", map[string]any{"email": "a@x.com", "password": pw}).Str("access_token")
	if r := c.Do("GET", "/x", nil, "Authorization", "Bearer "+tok); r.Status != 204 || seen != "a@x.com" {
		t.Fatalf("PrincipalFromContext: %d %q", r.Status, seen)
	}
	if identity.PrincipalFromContext(context.Background()) != nil {
		t.Fatal("principal from an empty context")
	}
}

func TestMailerFunc(t *testing.T) {
	var got identity.Message
	m := identity.MailerFunc(func(_ context.Context, msg identity.Message) error { got = msg; return errors.New("smtp down") })
	k := identitytest.New(t, identity.Config{}, identity.WithMailer(m))
	_ = k.ID.ForgotPassword(ctx, "nobody@x.com")
	_ = k.ID.Register(ctx, identity.RegisterInput{Email: "a@x.com", Password: pw}, identity.Meta{})
	k.ID.Flush()
	// Delivery failures are logged, never surfaced to the client.
	if got.Kind != identity.MailVerifyEmail {
		t.Fatalf("MailerFunc got %+v", got)
	}
}

// TestSessionCheck: the check captured by a request fails once its session
// ends: logout, or the account disabled.
func TestSessionCheck(t *testing.T) {
	k := identitytest.New(t, identity.Config{Development: true, SkipEmailVerification: true})
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.ID.Mount(app, "auth")
	checks := make(chan func(context.Context) error, 4)
	app.Get("/x", func(c *nitro.Ctx) error { checks <- k.ID.SessionCheck(c); return c.NoContent() }, k.ID.Middleware())
	c := identitytest.NewClient(t, identitytest.Serve(t, app))
	for _, e := range []string{"a@x.com", "b@x.com"} {
		_ = k.ID.Register(ctx, identity.RegisterInput{Email: e, Password: pw}, identity.Meta{})
	}
	token := func(email string) string {
		return c.Do("POST", "/auth/login", map[string]any{"email": email, "password": pw, "mode": "token"}).Str("access_token")
	}
	ta, tb := token("a@x.com"), token("b@x.com")
	c.Do("GET", "/x", nil, "Authorization", "Bearer "+ta)
	c.Do("GET", "/x", nil, "Authorization", "Bearer "+tb)
	checkA, checkB := <-checks, <-checks
	if checkA(ctx) != nil || checkB(ctx) != nil {
		t.Fatal("live sessions fail the check")
	}
	if r := c.Do("POST", "/auth/logout", nil, "Authorization", "Bearer "+ta); r.Status >= 300 {
		t.Fatalf("logout %d %s", r.Status, r.Raw)
	}
	if checkA(ctx) == nil {
		t.Error("check passes after logout")
	}
	b, _ := k.ID.AccountByEmail(ctx, "b@x.com")
	if err := k.ID.DisableAccount(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if checkB(ctx) == nil {
		t.Error("check passes after the account was disabled")
	}
}

func TestExportAccount(t *testing.T) {
	az := authz.MustNew(authz.Define(identity.OrgResources()...), authz.Roles{"owner": {"orgs.*", "members.*", "api_keys.*"}})
	k := identitytest.New(t, identity.Config{IPRateLimit: -1, Audit: true}, identity.WithAuthorizer(az), identity.WithOrganizations("owner"),
		identity.WithHooks(identity.Hooks{OnExportAccount: func(_ context.Context, a *identity.Account) (any, error) {
			return map[string]string{"plan": "pro", "email": a.Email}, nil
		}}))
	app := nitro.New()
	k.ID.Mount(app, "/auth")
	c := identitytest.NewClient(t, identitytest.Serve(t, app))
	ctx := context.Background()
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: "correct horse battery staple 42", Name: "Ana"}, identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	k.ID.Flush()
	if err := k.ID.VerifyEmail(ctx, k.Mailer.Token("ana@example.com", identity.MailVerifyEmail)); err != nil {
		t.Fatal(err)
	}
	cr, err := k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: "correct horse battery staple 42", Kind: identity.KindToken}, identity.Meta{IP: "1.2.3.4"})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := k.ID.AuthenticateBearer(ctx, cr.AccessToken)
	if _, err := k.ID.CreateOrg(ctx, p, "Acme", identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	h := []string{"Authorization", "Bearer " + cr.AccessToken}
	r := c.Do("GET", "/auth/me/export", nil, h...)
	if r.Status != 200 || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("export = %d %s", r.Status, r.Raw)
	}
	raw := string(r.Raw)
	for _, want := range []string{`"email":"ana@example.com"`, `"name":"Acme"`, `"owner"`, `"login_succeeded"`, `"plan":"pro"`, `"sessions":[{`} {
		if !strings.Contains(raw, want) {
			t.Errorf("export lacks %s: %s", want, raw)
		}
	}
	for _, secret := range []string{"$argon2", "password_hash", "credential"} {
		if strings.Contains(strings.ToLower(raw), secret) {
			t.Errorf("export carries %s", secret)
		}
	}
	// Without sudo, no export.
	k.Clock.Advance(2 * time.Hour)
	cr2, _ := k.ID.Refresh(ctx, cr.RefreshToken, identity.Meta{})
	if r := c.Do("GET", "/auth/me/export", nil, "Authorization", "Bearer "+cr2.AccessToken); r.Status != 401 && r.Status != 403 {
		t.Fatalf("export without sudo = %d %s", r.Status, r.Raw)
	}
}
