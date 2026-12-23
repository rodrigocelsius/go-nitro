package audit_test

import (
	"context"
	"encoding/csv"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/audit"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/audit/audittest"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

var ctx = context.Background()

const pw = "correct horse battery staple 42"

var perms = authz.Define(append(identity.OrgResources(), authz.Resource("platform", "audit"))...)

var roles = authz.Roles{
	"owner":  {"orgs.*", "members.*", "api_keys.*"},
	"viewer": {},
	"staff":  {"platform.audit"},
}

type syncSink struct{ s *audit.Service }

func (k syncSink) Record(e audit.Entry) { _ = k.s.Record(ctx, "", []audit.Entry{e}) }

type env struct {
	k   *identitytest.Kit
	s   *audit.Service
	web *identitytest.Client
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{}
	store := audit.NewMemoryStore()
	k := identitytest.New(t, identity.Config{IPRateLimit: -1}, identity.WithAuthorizer(authz.MustNew(perms, roles)), identity.WithOrganizations("owner"),
		identity.WithHooks(identity.Hooks{OnEvent: func(_ context.Context, ev identity.Event) {
			if e.s != nil && ev.Type == identity.EventLoginFailed {
				syncSink{e.s}.Record(audit.FromEvent(ev))
			}
		}}))
	e.k, e.s = k, audit.New(k.ID, store)
	app := nitro.New()
	app.UsePost(audit.Middleware("api", syncSink{e.s}, nil))
	k.ID.Mount(app, "/auth")
	e.s.MountOrg(app, "/auth")
	e.s.MountAdmin(app, "/admin", "platform.audit")
	e.s.MountIngest(app, "/internal/audit", func(c *nitro.Ctx) (string, error) {
		if c.Header("Authorization") != "Bearer svc-token" {
			return "", identity.ErrUnauthenticated
		}
		return "billing", nil
	})
	e.web = identitytest.NewClient(t, identitytest.Serve(t, app))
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
	p, _ := e.k.ID.AuthenticateBearer(ctx, cr.AccessToken)
	return p, []string{"Authorization", "Bearer " + cr.AccessToken}
}

func TestOrganizationLog(t *testing.T) {
	e := newEnv(t)
	p, _ := e.login(t, "ana@example.com")
	org, err := e.k.ID.CreateOrgWith(ctx, p, identity.OrgInput{Name: "Acme", Slug: "acme"}, identity.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	_, h := e.login(t, "ana@example.com")
	if r := e.web.Do("PATCH", "/auth/orgs/"+org.ID, map[string]any{"name": "=HYPERLINK(\"x\")"}, h...); r.Status != 200 {
		t.Fatalf("rename = %d %s", r.Status, r.Raw)
	}
	r := e.web.Do("POST", "/auth/orgs/"+org.ID+"/api-keys", map[string]any{"name": "ci", "permissions": []string{"members.manage"}}, h...)
	keyID, _ := r.Body["api_key"].(map[string]any)["id"].(string)
	e.web.Do("DELETE", "/auth/orgs/"+org.ID+"/api-keys/"+keyID, nil, h...)
	e.web.Do("GET", "/auth/orgs/"+org.ID, nil, h...) // reads are not audited

	r = e.web.Do("GET", "/auth/orgs/"+org.ID+"/audit", nil, h...)
	entries, _ := r.Body["entries"].([]any)
	if r.Status != 200 || len(entries) < 3 {
		t.Fatalf("log = %d %s", r.Status, r.Raw)
	}
	var actions []string
	for _, x := range entries {
		m := x.(map[string]any)
		actions = append(actions, m["action"].(string))
		if m["org_id"] != org.ID || m["actor_email"] != "ana@example.com" || m["service"] != "api" {
			t.Errorf("entry = %v", m)
		}
	}
	for _, want := range []string{"PATCH /auth/orgs/{org}", "POST /auth/orgs/{org}/api-keys", "DELETE /auth/orgs/{org}/api-keys/{id}"} {
		if !slices.Contains(actions, want) {
			t.Errorf("no %q in %v", want, actions)
		}
	}
	if actions[0] != "DELETE /auth/orgs/{org}/api-keys/{id}" {
		t.Errorf("not newest first: %v", actions)
	}
	// Filters and formats.
	r = e.web.Do("GET", "/auth/orgs/"+org.ID+"/audit?action=DELETE+&limit=5", nil, h...)
	if got := r.Body["entries"].([]any); len(got) != 1 {
		t.Fatalf("action filter = %s", r.Raw)
	}
	r = e.web.Do("GET", "/auth/orgs/"+org.ID+"/audit?format=csv", nil, h...)
	rows, err := csv.NewReader(strings.NewReader(string(r.Raw))).ReadAll()
	if err != nil || len(rows) < 4 || rows[0][0] != "at" || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("csv = %v %s", err, r.Raw)
	}
	r = e.web.Do("GET", "/auth/orgs/"+org.ID+"/audit?format=ndjson", nil, h...)
	if lines := strings.Split(strings.TrimSpace(string(r.Raw)), "\n"); len(lines) < 3 {
		t.Fatalf("ndjson = %s", r.Raw)
	}
	if r := e.web.Do("GET", "/auth/orgs/"+org.ID+"/audit?since=yesterday", nil, h...); r.Status != 400 {
		t.Fatalf("bad since = %d", r.Status)
	}
	if r := e.web.Do("GET", "/auth/orgs/"+org.ID+"/audit?format=xml", nil, h...); r.Status != 400 {
		t.Fatalf("bad format = %d", r.Status)
	}
	// Access: members without the permission, strangers.
	vp, vh := e.login(t, "bob@example.com")
	if err := e.k.ID.AssignRole(ctx, vp.AccountID, "viewer", org.ID); err != nil {
		t.Fatal(err)
	}
	if r := e.web.Do("GET", "/auth/orgs/"+org.ID+"/audit", nil, vh...); r.Status != 403 {
		t.Fatalf("viewer = %d", r.Status)
	}
	_, sh := e.login(t, "eve@example.com")
	if r := e.web.Do("GET", "/auth/orgs/"+org.ID+"/audit", nil, sh...); r.Status != 404 {
		t.Fatalf("stranger = %d", r.Status)
	}
	if r := e.web.Do("GET", "/admin/audit", nil, h...); r.Status != 403 {
		t.Fatalf("owner on the platform log = %d", r.Status)
	}
	staff, _ := e.login(t, "root@example.com")
	if err := e.k.ID.AssignRole(ctx, staff.AccountID, "staff", ""); err != nil {
		t.Fatal(err)
	}
	_, rh := e.login(t, "root@example.com")
	if r := e.web.Do("GET", "/admin/audit?org="+org.ID, nil, rh...); r.Status != 200 || len(r.Body["entries"].([]any)) < 3 {
		t.Fatalf("platform log = %d %s", r.Status, r.Raw)
	}

	// Other services send theirs, as themselves, naming the org by slug.
	body := map[string]any{"entries": []map[string]any{{"service": "spoofed", "actor_type": "account", "actor_id": "x", "org_id": "acme", "action": "POST /v1/invoices/{id}/pay", "status": 200}}}
	if r := e.web.Do("POST", "/internal/audit", body); r.Status != 401 {
		t.Fatalf("ingest without a token = %d", r.Status)
	}
	if r := e.web.Do("POST", "/internal/audit", body, "Authorization", "Bearer svc-token"); r.Status != 204 {
		t.Fatalf("ingest = %d %s", r.Status, r.Raw)
	}
	r = e.web.Do("GET", "/auth/orgs/"+org.ID+"/audit?service=billing", nil, h...)
	if got := r.Body["entries"].([]any); len(got) != 1 || got[0].(map[string]any)["org_id"] != org.ID {
		t.Fatalf("ingested = %s", r.Raw)
	}

	// Identity events through Hooks.OnEvent.
	_, _ = e.k.ID.Login(ctx, identity.LoginInput{Email: "ana@example.com", Password: "wrong password here", Kind: identity.KindToken}, identity.Meta{IP: "9.9.9.9"})
	all, _ := e.s.All(ctx, audit.Query{ActionPrefix: "auth."})
	if len(all) != 1 || all[0].Status != 401 || all[0].IP != "9.9.9.9" {
		t.Fatalf("events = %+v", all)
	}
}

func TestBatcherFlushesOnClose(t *testing.T) {
	var got []audit.Entry
	b := &audit.Batcher{Flush: func(_ context.Context, es []audit.Entry) error { got = append(got, es...); return nil }}
	for range 3 {
		b.Record(audit.Entry{Action: "x"})
	}
	b.Close()
	b.Record(audit.Entry{Action: "after"})
	if len(got) != 3 {
		t.Fatalf("flushed %d", len(got))
	}
	fails := 0
	b2 := &audit.Batcher{Flush: func(context.Context, []audit.Entry) error { fails++; return errors.New("down") }}
	b2.Record(audit.Entry{})
	b2.Close()
	if fails != 1 {
		t.Fatalf("flush attempts = %d", fails)
	}
}

func TestNormalize(t *testing.T) {
	a, org, targets := audit.Normalize("/v1/organizations/acme/databases/01a26105-6188-7779-a93b-0b76a1e961b0/branches/br_abcdefghijkl")
	if a != "/v1/organizations/{org}/databases/{id}/branches/{id}" || org != "acme" || len(targets) != 2 {
		t.Fatalf("Normalize = %q %q %v", a, org, targets)
	}
}

func TestPrune(t *testing.T) {
	k := identitytest.New(t, identity.Config{})
	s := audit.New(k.ID, audit.NewMemoryStore())
	_ = s.Record(ctx, "x", []audit.Entry{{At: k.Clock.Now().Add(-48 * time.Hour), Action: "old"}, {Action: "new"}})
	if n, err := s.Prune(ctx, 24*time.Hour); err != nil || n != 1 {
		t.Fatalf("Prune = %d, %v", n, err)
	}
}

func TestMemoryStore(t *testing.T) {
	audittest.StoreSuite(t, func(*testing.T) audit.Store { return audit.NewMemoryStore() })
}
