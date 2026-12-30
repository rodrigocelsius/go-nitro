package sso_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/sso"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/sso/ssotest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

var ctx = context.Background()

const pw = "correct horse battery staple 42"

var perms = authz.Define(append(identity.OrgResources(), authz.Resource("db", "read", "write"), authz.Resource("platform", "admin"))...)

var roles = authz.Roles{
	"owner":     {"orgs.*", "members.*", "api_keys.*", "db.*"},
	"developer": {"db.*"},
	"viewer":    {"db.read"},
	"staff":     {"platform.admin"},
}

// fakeSAML answers with JSON instead of signed XML.
type fakeSAML struct{}

type fakeAnswer struct {
	ID, Issuer, Subject, Email, Name string
}

func (fakeSAML) AuthURL(c *sso.Connection, sp sso.ServiceProvider, relay string) (string, error) {
	return c.IdPSSOURL + "?sp=" + url.QueryEscape(sp.EntityID) + "&RelayState=" + url.QueryEscape(relay), nil
}

func (fakeSAML) Assertion(c *sso.Connection, sp sso.ServiceProvider, encoded string) (*sso.Assertion, error) {
	var a fakeAnswer
	if json.Unmarshal([]byte(encoded), &a) != nil || a.Issuer != c.IdPEntityID {
		return nil, sso.Rejected("bad answer")
	}
	return &sso.Assertion{ID: a.ID, Subject: a.Subject, Email: sso.EmailFrom(a.Email, nil), Name: a.Name, Expires: time.Now().Add(5 * time.Minute)}, nil
}

func (fakeSAML) Metadata(sp sso.ServiceProvider) ([]byte, error) {
	return []byte(`<EntityDescriptor entityID="` + sp.EntityID + `"/>`), nil
}

func certPEM(t *testing.T) string {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "idp"}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

type env struct {
	k    *identitytest.Kit
	s    *sso.Service
	web  *identitytest.Client
	dns  map[string][]string
	cert string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	k := identitytest.New(t, identity.Config{IPRateLimit: -1, Development: true}, identity.WithAuthorizer(authz.MustNew(perms, roles)), identity.WithOrganizations("owner"))
	e := &env{k: k, dns: map[string][]string{}, cert: certPEM(t)}
	s, err := sso.New(k.ID, fakeSAML{}, sso.Config{BaseURL: "https://api.test/sso", RecordPrefix: "acme"}, sso.WithRoles("developer", "viewer"),
		sso.WithLookupTXT(func(_ context.Context, name string) ([]string, error) { return e.dns[name], nil }))
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	app := nitro.New()
	k.ID.Mount(app, "/auth")
	s.MountSettings(app, "/auth")
	s.Mount(app, "/sso")
	e.web = identitytest.NewClient(t, identitytest.Serve(t, app))
	e.web.HTTP.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return e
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

// org makes an organization owned by owner with a connection for domains,
// proved, and returns its id.
func (e *env) org(t *testing.T, owner string, enforce bool, domains ...string) string {
	t.Helper()
	p, _ := e.login(t, owner)
	o, err := e.k.ID.CreateOrg(ctx, p, "Org of "+owner, identity.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	_, h := e.login(t, owner)
	r := e.web.Do("PUT", "/auth/orgs/"+o.ID+"/sso", map[string]any{
		"idp_entity_id": "https://idp.test/" + o.ID, "idp_sso_url": "https://idp.test/sso", "idp_certificate": e.cert,
		"domains": domains, "default_role": "viewer", "enforce": enforce,
	}, h...)
	if r.Status != 200 || r.Body["enabled"] != true {
		t.Fatalf("configure = %d %s", r.Status, r.Raw)
	}
	for _, d := range r.Body["connection"].(map[string]any)["domains"].([]any) {
		dm := d.(map[string]any)
		e.dns[sso.RecordName("acme", dm["name"].(string))] = []string{"v=spf1", sso.RecordValue("acme", dm["token"].(string))}
	}
	r = e.web.Do("POST", "/auth/orgs/"+o.ID+"/sso/verify", nil, h...)
	if r.Status != 200 {
		t.Fatalf("verify = %d %s", r.Status, r.Raw)
	}
	return o.ID
}

func (e *env) answer(orgID, id, email string) string {
	b, _ := json.Marshal(fakeAnswer{ID: id, Issuer: "https://idp.test/" + orgID, Subject: "sub-" + email, Email: email, Name: "Bob B"})
	return string(b)
}

// signIn runs start → provider → acs and returns the final redirect.
func (e *env) signIn(t *testing.T, start, orgID, answer string) (*url.URL, string) {
	t.Helper()
	r := e.web.Do("GET", start, nil)
	loc, _ := url.Parse(r.Header.Get("Location"))
	if r.Status != 302 || loc.Host != "idp.test" {
		t.Fatalf("start = %d %s %s", r.Status, r.Header.Get("Location"), r.Raw)
	}
	relay := loc.Query().Get("RelayState")
	return e.acs(t, orgID, answer, relay)
}

func (e *env) acs(t *testing.T, orgID, answer, relay string) (*url.URL, string) {
	t.Helper()
	resp, err := e.web.HTTP.PostForm(e.web.Base+"/sso/"+orgID+"/acs", url.Values{"SAMLResponse": {answer}, "RelayState": {relay}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	return loc, strings.Join(resp.Header.Values("Set-Cookie"), "; ")
}

func TestSignInFlow(t *testing.T) {
	e := newEnv(t)
	orgID := e.org(t, "ana@acme.test", false, "acme.test", "Acme.io.")

	r := e.web.Do("POST", "/sso/discover", map[string]string{"email": "Bob@ACME.test"})
	if r.Body["enabled"] != true || r.Body["org_id"] != orgID {
		t.Fatalf("discover = %s", r.Raw)
	}
	if r := e.web.Do("POST", "/sso/discover", map[string]string{"email": "bob@other.test"}); r.Body["enabled"] != false {
		t.Fatalf("discover other = %s", r.Raw)
	}
	if r := e.web.Do("GET", "/sso/"+orgID+"/metadata", nil); r.Status != 200 || !strings.Contains(string(r.Raw), "https://api.test/sso/"+orgID) {
		t.Fatalf("metadata = %d %s", r.Status, r.Raw)
	}

	// A new person: the account is created verified and joins as viewer.
	loc, cookie := e.signIn(t, "/sso/start?email=bob@acme.test&redirect=/dash", orgID, e.answer(orgID, "a1", "bob@acme.test"))
	if loc.String() != "https://app.test/dash" || !strings.Contains(cookie, e.k.ID.Config().CookieName+"=") {
		t.Fatalf("finish = %s, cookie %q", loc, cookie)
	}
	a, err := e.k.ID.AccountByEmail(ctx, "bob@acme.test")
	if err != nil || !a.EmailVerified() || a.Name != "Bob B" {
		t.Fatalf("account = %+v, %v", a, err)
	}
	if got, _ := e.k.ID.RolesOf(ctx, a.ID, orgID); !slices.Equal(got, []string{"viewer"}) {
		t.Fatalf("roles = %v", got)
	}
	// Replaying the same assertion is refused.
	if loc, _ := e.signIn(t, "/sso/start?org="+orgID, orgID, e.answer(orgID, "a1", "bob@acme.test")); loc.Query().Get("error") != "sso_rejected" {
		t.Fatalf("replay = %s", loc)
	}
	// An address outside the verified domains is refused.
	if loc, _ := e.signIn(t, "/sso/start?org="+orgID, orgID, e.answer(orgID, "a2", "eve@evil.test")); loc.Query().Get("error") != "sso_domain" {
		t.Fatalf("other domain = %s", loc)
	}
	// Another provider's answer is refused.
	bad := strings.Replace(e.answer(orgID, "a3", "bob@acme.test"), orgID, "x", 1)
	if loc, _ := e.signIn(t, "/sso/start?org="+orgID, orgID, bad); loc.Query().Get("error") != "sso_rejected" {
		t.Fatalf("foreign issuer = %s", loc)
	}
	// Started at the provider: sent back through start.
	if loc, _ := e.acs(t, orgID, e.answer(orgID, "a4", "bob@acme.test"), ""); loc.String() != "https://api.test/sso/start?org="+orgID {
		t.Fatalf("IdP-initiated = %s", loc)
	}
	// A forged RelayState fails the state check.
	if loc, _ := e.acs(t, orgID, e.answer(orgID, "a5", "bob@acme.test"), "forged"); loc.Query().Get("error") != "oauth_state" {
		t.Fatalf("forged relay = %s", loc)
	}
	// An existing member keeps its role; the identity is linked once.
	if err := e.k.ID.UnassignRole(ctx, a.ID, "viewer", orgID); err != nil {
		t.Fatal(err)
	}
	if err := e.k.ID.AssignRole(ctx, a.ID, "developer", orgID); err != nil {
		t.Fatal(err)
	}
	e.signIn(t, "/sso/start?org="+orgID, orgID, e.answer(orgID, "a6", "bob@acme.test"))
	if got, _ := e.k.ID.RolesOf(ctx, a.ID, orgID); !slices.Equal(got, []string{"developer"}) {
		t.Fatalf("roles after another sign-in = %v", got)
	}

	// Token mode: a login code for the verifier, with amr sso.
	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	start := "/sso/start?org=" + orgID + "&mode=token&redirect=/cb&code_challenge=" + base64.RawURLEncoding.EncodeToString(sum[:])
	loc, _ = e.signIn(t, start, orgID, e.answer(orgID, "a7", "bob@acme.test"))
	frag, _ := url.ParseQuery(loc.Fragment)
	// The HTTP route is there without any OAuth provider (no code: 4xx, not 404).
	if r := e.web.Do("POST", "/auth/oauth/exchange", map[string]string{"login_code": "x", "code_verifier": verifier}); r.Status == 404 || r.Status < 400 {
		t.Fatalf("exchange route = %d", r.Status)
	}
	cr, err := e.k.ID.ExchangeOAuthCode(ctx, frag.Get("login_code"), verifier, identity.Meta{})
	if err != nil || !slices.Equal(cr.Session.AMR, []string{identity.AMRSSO}) {
		t.Fatalf("exchange = %+v, %v (%s)", cr, err, loc)
	}
	// Platform accounts never sign in through an organization.
	staff, _ := e.login(t, "root@acme.test")
	if err := e.k.ID.AssignRole(ctx, staff.AccountID, "staff", ""); err != nil {
		t.Fatal(err)
	}
	if loc, _ := e.signIn(t, "/sso/start?org="+orgID, orgID, e.answer(orgID, "a8", "root@acme.test")); loc.Query().Get("error") != "sso_rejected" {
		t.Fatalf("staff = %s", loc)
	}
	if r := e.web.Do("GET", "/sso/start?email=x@unknown.test", nil); r.Status != 404 {
		t.Fatalf("start for an unknown domain = %d", r.Status)
	}
}

func TestEnforce(t *testing.T) {
	e := newEnv(t)
	e.login(t, "bob@acme.test") // signs in with a password before enforcement
	e.login(t, "root@acme.test")
	root, _ := e.k.ID.AccountByEmail(ctx, "root@acme.test")
	if err := e.k.ID.AssignRole(ctx, root.ID, "staff", ""); err != nil {
		t.Fatal(err)
	}
	orgID := e.org(t, "ana@corp.test", true, "acme.test")
	_, err := e.k.ID.Login(ctx, identity.LoginInput{Email: "bob@acme.test", Password: pw, Kind: identity.KindToken}, identity.Meta{})
	if !errors.Is(err, identity.ErrSSORequired) {
		t.Fatalf("password sign-in under enforcement = %v", err)
	}
	if _, err := e.k.ID.Login(ctx, identity.LoginInput{Email: "root@acme.test", Password: pw, Kind: identity.KindToken}, identity.Meta{}); err != nil {
		t.Fatalf("staff = %v", err)
	}
	if _, err := e.k.ID.Login(ctx, identity.LoginInput{Email: "ana@corp.test", Password: pw, Kind: identity.KindToken}, identity.Meta{}); err != nil {
		t.Fatalf("another domain = %v", err)
	}
	if loc, _ := e.signIn(t, "/sso/start?email=bob@acme.test", orgID, e.answer(orgID, "b1", "bob@acme.test")); loc.Query().Get("error") != "" {
		t.Fatalf("SSO under enforcement = %s", loc)
	}
	// Deleting the organization lifts it.
	p, _ := e.login(t, "ana@corp.test")
	if err := e.k.ID.DeleteOrg(ctx, p, orgID, identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.k.ID.Login(ctx, identity.LoginInput{Email: "bob@acme.test", Password: pw, Kind: identity.KindToken}, identity.Meta{}); err != nil {
		t.Fatalf("after deletion = %v", err)
	}
}

func TestSettings(t *testing.T) {
	e := newEnv(t)
	orgID := e.org(t, "ana@acme.test", false, "acme.test")
	_, h := e.login(t, "ana@acme.test")
	base := map[string]any{"idp_entity_id": "https://idp.test/x", "idp_sso_url": "https://idp.test/sso", "idp_certificate": e.cert, "domains": []string{"acme.test"}}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range base {
			m[a] = b
		}
		m[k] = v
		return m
	}
	for _, bad := range []map[string]any{
		with("idp_sso_url", "http://idp.test/sso"), with("idp_certificate", "garbage"), with("domains", []string{"not a domain"}),
		with("domains", []string{}), with("default_role", "owner"), with("default_role", "staff"), with("idp_entity_id", ""),
	} {
		if r := e.web.Do("PUT", "/auth/orgs/"+orgID+"/sso", bad, h...); r.Status != 422 {
			t.Errorf("configure %v = %d %s", bad, r.Status, r.Raw)
		}
	}
	// The proof of a kept domain survives a change.
	r := e.web.Do("PUT", "/auth/orgs/"+orgID+"/sso", with("domains", []string{"acme.test", "new.test"}), h...)
	ds := r.Body["connection"].(map[string]any)["domains"].([]any)
	if r.Status != 200 || ds[0].(map[string]any)["verified_at"] == nil || ds[1].(map[string]any)["verified_at"] != nil {
		t.Fatalf("change = %d %s", r.Status, r.Raw)
	}
	// Another organization cannot take a proved domain.
	other := e.org(t, "zed@zed.test", false, "zed.test")
	_, hz := e.login(t, "zed@zed.test")
	r = e.web.Do("PUT", "/auth/orgs/"+other+"/sso", with("domains", []string{"zed.test", "acme.test"}), hz...)
	if r.Status != 200 {
		t.Fatalf("claim = %d %s", r.Status, r.Raw)
	}
	e.web.Do("POST", "/auth/orgs/"+other+"/sso/verify", nil, hz...)
	r = e.web.Do("GET", "/auth/orgs/"+other+"/sso", nil, hz...)
	for _, d := range r.Body["connection"].(map[string]any)["domains"].([]any) {
		if dm := d.(map[string]any); dm["name"] == "acme.test" && dm["verified_at"] != nil {
			t.Fatal("a second organization proved acme.test")
		}
	}
	// Access.
	member, _ := e.login(t, "bob@acme.test")
	if err := e.k.ID.AssignRole(ctx, member.AccountID, "viewer", orgID); err != nil {
		t.Fatal(err)
	}
	_, hb := e.login(t, "bob@acme.test")
	if r := e.web.Do("GET", "/auth/orgs/"+orgID+"/sso", nil, hb...); r.Status != 403 {
		t.Fatalf("viewer reads = %d", r.Status)
	}
	if r := e.web.Do("DELETE", "/auth/orgs/"+orgID+"/sso", nil, hz...); r.Status != 404 {
		t.Fatalf("stranger deletes = %d", r.Status)
	}
	if r := e.web.Do("DELETE", "/auth/orgs/"+orgID+"/sso", nil, h...); r.Status != 204 {
		t.Fatalf("delete = %d %s", r.Status, r.Raw)
	}
	if r := e.web.Do("GET", "/sso/"+orgID+"/metadata", nil); r.Status != 404 {
		t.Fatalf("metadata after delete = %d", r.Status)
	}
}

func TestNew(t *testing.T) {
	k := identitytest.New(t, identity.Config{}, identity.WithAuthorizer(authz.MustNew(perms, roles)), identity.WithOrganizations("owner"))
	cfg := sso.Config{BaseURL: "https://api.test/sso"}
	for name, try := range map[string]func() error{
		"no protocol": func() error { _, err := sso.New(k.ID, nil, cfg, sso.WithRoles("viewer")); return err },
		"no base":     func() error { _, err := sso.New(k.ID, fakeSAML{}, sso.Config{}, sso.WithRoles("viewer")); return err },
		"no roles":    func() error { _, err := sso.New(k.ID, fakeSAML{}, cfg); return err },
		"owner":       func() error { _, err := sso.New(k.ID, fakeSAML{}, cfg, sso.WithRoles("owner")); return err },
	} {
		if try() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestHelpers(t *testing.T) {
	if got, err := sso.NormalizeDomains([]string{" Acme.COM. ", "acme.com", "b.io"}); err != nil || !slices.Equal(got, []string{"acme.com", "b.io"}) {
		t.Fatalf("NormalizeDomains = %v, %v", got, err)
	}
	if sso.EmailFrom("x123", map[string]string{"mail": "A@B.C"}) != "a@b.c" || sso.EmailFrom("a@b.c", nil) != "a@b.c" || sso.EmailFrom("x", nil) != "" {
		t.Fatal("EmailFrom")
	}
	if sso.NameFrom(map[string]string{"givenName": "Ana", "sn": "Lima"}) != "Ana Lima" {
		t.Fatal("NameFrom")
	}
}

func TestMemoryStore(t *testing.T) {
	ssotest.StoreSuite(t, func(*testing.T) sso.Store { return sso.NewMemoryStore() })
}

func FuzzNormalizeDomains(f *testing.F) {
	for _, s := range []string{"acme.com", " A.B.C. ", "x", "..", "a-.com", strings.Repeat("a", 70) + ".com"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out, err := sso.NormalizeDomains([]string{s})
		if err == nil && (len(out) != 1 || strings.ContainsAny(out[0], " @/") || out[0] != strings.ToLower(out[0])) {
			t.Fatalf("NormalizeDomains(%q) = %v", s, out)
		}
		_ = sso.EmailFrom(s, map[string]string{"mail": s})
	})
}
