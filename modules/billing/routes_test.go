package billing_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	nitrodomain "github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/billingtest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// The test session: X-Owner is the tenant, X-Role the role, X-Sudo a
// recent re-authentication.
var perms = map[string][]string{
	"viewer": {billing.PermRead},
	"member": {billing.PermRead, billing.PermManage},
	"admin":  {billing.PermRead, billing.PermManage, billing.PermAdmin},
}

type api struct {
	*kit
	base string
}

func newAPI(t *testing.T) *api {
	k := newKit(t, billing.WithOwnerOf(func(c *nitro.Ctx) (string, error) {
		o, _ := c.Get("owner").(string)
		if o == "" {
			return "", billing.ErrUnauthenticated
		}
		return o, nil
	}))
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	session := func(c *nitro.Ctx) error {
		if o := c.Header("X-Owner"); o != "" {
			c.Set("owner", strings.Clone(o))
			c.Set("role", strings.Clone(c.Header("X-Role")))
		}
		return nil
	}
	authorize := billing.AuthorizeWith(func(c *nitro.Ctx, perm string) error {
		if c.Get("owner") == nil {
			return billing.ErrUnauthenticated
		}
		role, _ := c.Get("role").(string)
		for _, p := range perms[role] {
			if p == perm {
				return nil
			}
		}
		return billing.ErrForbidden
	})
	sudo := billing.Sudo(func(c *nitro.Ctx) error {
		if c.Header("X-Sudo") != "1" {
			return &billing.Error{Status: 403, Code: "REAUTH_REQUIRED", Message: "confirm your password"}
		}
		return nil
	})
	k.b.Mount(app, "/billing", billing.Use(session), authorize,
		billing.CustomerOf(func(c *nitro.Ctx) (billing.CustomerInput, error) {
			return billing.CustomerInput{Name: "Team " + c.Get("owner").(string)}, nil
		}))
	k.b.MountAdmin(app, "/admin/billing", billing.Use(session), authorize, sudo,
		billing.ActorOf(func(c *nitro.Ctx) string { return "staff:" + c.Get("owner").(string) }))
	app.Post("/projects", func(c *nitro.Ctx) error { return c.Created(nitro.Map{"ok": true}) }, session,
		k.b.Within("projects", func(c *nitro.Ctx) (int64, error) { return 2, nil }))
	app.Get("/sso", func(c *nitro.Ctx) error { return c.OK(nitro.Map{"ok": true}) }, session, k.b.Require("sso"))
	app.Get("/app", func(c *nitro.Ctx) error { return c.OK(nitro.Map{"ok": true}) }, session, k.b.RequireActive())
	return &api{kit: k, base: billingtest.Serve(t, app)}
}

type reply struct {
	status int
	body   map[string]any
	raw    string
	header http.Header
}

func (r reply) code() string { s, _ := r.body["code"].(string); return s }

func (a *api) do(t *testing.T, method, path, owner, role string, body any, sudo ...bool) reply {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, a.base+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if owner != "" {
		req.Header.Set("X-Owner", owner)
		req.Header.Set("X-Role", role)
	}
	if len(sudo) > 0 && sudo[0] {
		req.Header.Set("X-Sudo", "1")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := reply{status: res.StatusCode, raw: string(raw), header: res.Header}
	_ = json.Unmarshal(raw, &out.body)
	return out
}

func TestRoutesFlow(t *testing.T) {
	a := newAPI(t)
	r := a.do(t, "GET", "/billing/plans", "", "", nil)
	plans, _ := r.body["plans"].([]any)
	if r.status != 200 || len(plans) != 3 || !strings.Contains(r.raw, `"formatted":"BRL 49.00"`) {
		t.Fatalf("plans %d %s", r.status, r.raw)
	}
	if r = a.do(t, "GET", "/billing/", "t1", "member", nil); r.status != 200 || r.body["plan"] != "free" {
		t.Fatalf("summary before %d %s", r.status, r.raw)
	}
	// Preview and the real subscription agree.
	pre := a.do(t, "POST", "/billing/subscription?preview=true", "t1", "member", map[string]any{"plan": "basic"})
	if pre.status != 200 || pre.body["preview"] != true {
		t.Fatalf("preview %d %s", pre.status, pre.raw)
	}
	if r = a.do(t, "GET", "/billing/", "t1", "member", nil); r.body["plan"] != "free" {
		t.Fatal("preview subscribed")
	}
	r = a.do(t, "POST", "/billing/subscription", "t1", "member", map[string]any{"plan": "basic"})
	if r.status != 201 || r.body["recurring"] != pre.body["recurring"] || r.body["adjustment"] != pre.body["adjustment"] {
		t.Fatalf("subscribe %d %s vs %s", r.status, r.raw, pre.raw)
	}
	if c, _ := a.b.Customer(ctx, "t1"); c == nil || c.Name != "Team t1" {
		t.Fatal("customer not created from the session")
	}
	a.clock.Advance(10 * day)
	pre = a.do(t, "POST", "/billing/subscription?preview=true", "t1", "member", map[string]any{"plan": "pro"})
	r = a.do(t, "POST", "/billing/subscription", "t1", "member", map[string]any{"plan": "pro"})
	if r.status != 201 || pre.body["adjustment"] != r.body["adjustment"] || pre.body["adjustment"] == 0.0 {
		t.Fatalf("change %s vs %s", r.raw, pre.raw)
	}
	r = a.do(t, "POST", "/billing/subscription", "t1", "member", map[string]any{"plan": "pro", "interval": "week"})
	if r.status != 422 {
		t.Fatalf("bad interval %d", r.status)
	}
	if r = a.do(t, "POST", "/billing/subscription/cancel", "t1", "member", nil); r.status != 200 {
		t.Fatalf("cancel %d %s", r.status, r.raw)
	}
	if r = a.do(t, "POST", "/billing/subscription/resume", "t1", "member", nil); r.status != 200 {
		t.Fatalf("resume %d %s", r.status, r.raw)
	}
	r = a.do(t, "POST", "/billing/payment-method", "t1", "member", map[string]any{"success_url": "javascript:alert(1)"})
	if r.status != 422 {
		t.Fatalf("open redirect %d %s", r.status, r.raw)
	}
	// Without BILLING_APP_URL (and not in development) no return URL is
	// accepted: nothing would keep the redirect on the app.
	if r = a.do(t, "POST", "/billing/payment-method", "t1", "member", map[string]any{"success_url": "https://app.example/ok"}); r.status != 422 || !strings.Contains(r.raw, "BILLING_APP_URL") {
		t.Fatalf("setup without BILLING_APP_URL %d %s", r.status, r.raw)
	}
	if _, err := a.b.RecordUsage(ctx, "t1", "api_calls", 2_000_000, "u1"); err != nil {
		t.Fatal(err)
	}
	if r = a.do(t, "GET", "/billing/usage?meter=api_calls", "t1", "viewer", nil); !strings.Contains(r.raw, `"api_calls":2000000`) {
		t.Fatalf("usage %s", r.raw)
	}
	a.clock.Advance(25 * day)
	a.round(t)
	r = a.do(t, "GET", "/billing/invoices", "t1", "viewer", nil)
	invs, _ := r.body["invoices"].([]any)
	if r.status != 200 || len(invs) != 1 || r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("invoices %d %s", r.status, r.raw)
	}
	id := invs[0].(map[string]any)["id"].(string)
	r = a.do(t, "GET", "/billing/invoices/"+id+"?format=html", "t1", "viewer", nil)
	if r.status != 200 || !strings.Contains(r.raw, "Team t1") || !strings.Contains(r.raw, "BRL ") ||
		!strings.Contains(r.header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("html %d %s", r.status, r.raw)
	}
}

// Every owner route refuses other owners, missing sessions and roles
// without the permission.
func TestRoutesMatrix(t *testing.T) {
	a := newAPI(t)
	for _, o := range []string{"t1", "t2"} {
		a.customer(t, o)
		if _, err := a.b.Subscribe(ctx, o, "basic", billing.Month); err != nil {
			t.Fatal(err)
		}
	}
	a.pay.SetNext(billing.ChargePending)
	a.clock.Advance(31 * day)
	a.round(t)
	inv1 := a.invoices(t, "t1")[0].ID
	inv2 := a.invoices(t, "t2")[0].ID

	type route struct {
		method, path string
		perm         string
		body         any
	}
	routes := []route{
		{"GET", "/billing/", billing.PermRead, nil},
		{"GET", "/billing/invoices", billing.PermRead, nil},
		{"GET", "/billing/invoices/" + inv1, billing.PermRead, nil},
		{"GET", "/billing/usage", billing.PermRead, nil},
		{"PUT", "/billing/customer", billing.PermManage, map[string]any{"name": "X"}},
		{"POST", "/billing/subscription?preview=true", billing.PermManage, map[string]any{"plan": "pro"}},
		{"POST", "/billing/coupon", billing.PermManage, map[string]any{"code": "NOPE1"}},
		{"POST", "/billing/payment-method", billing.PermManage, map[string]any{"success_url": "https://app.example/"}},
		{"POST", "/billing/invoices/" + inv1 + "/pay", billing.PermManage, nil},
		{"GET", "/admin/billing/customers", billing.PermAdmin, nil},
		{"GET", "/admin/billing/customers/t1", billing.PermAdmin, nil},
		{"GET", "/admin/billing/invoices", billing.PermAdmin, nil},
		{"GET", "/admin/billing/invoices/" + inv1, billing.PermAdmin, nil},
		{"GET", "/admin/billing/coupons", billing.PermAdmin, nil},
		{"POST", "/admin/billing/round", billing.PermAdmin, nil},
	}
	for _, rt := range routes {
		if r := a.do(t, rt.method, rt.path, "", "", rt.body); r.status != 401 {
			t.Errorf("%s %s anonymous: %d", rt.method, rt.path, r.status)
		}
		for role, ps := range perms {
			allowed := false
			for _, p := range ps {
				allowed = allowed || p == rt.perm
			}
			r := a.do(t, rt.method, rt.path, "t1", role, rt.body)
			if allowed && r.status >= 400 && r.code() != "INVALID_INPUT" {
				t.Errorf("%s %s as %s: %d %s", rt.method, rt.path, role, r.status, r.raw)
			}
			if !allowed && r.status != 403 {
				t.Errorf("%s %s as %s: %d, want 403", rt.method, rt.path, role, r.status)
			}
		}
	}
	// IDOR: t2's invoice through t1's session.
	for _, p := range []string{"/billing/invoices/" + inv2, "/billing/invoices/" + inv2 + "?format=html"} {
		if r := a.do(t, "GET", p, "t1", "admin", nil); r.status != 404 {
			t.Errorf("GET %s: %d", p, r.status)
		}
	}
	if r := a.do(t, "POST", "/billing/invoices/"+inv2+"/pay", "t1", "admin", nil); r.status != 404 {
		t.Errorf("pay another owner's invoice: %d", r.status)
	}
	for _, bad := range []string{"../x", "inv_ZZ", "x"} {
		if r := a.do(t, "GET", "/billing/invoices/"+bad, "t1", "admin", nil); r.status != 404 {
			t.Errorf("id %q: %d", bad, r.status)
		}
	}
	// The body never chooses the owner.
	a.do(t, "PUT", "/billing/customer", "t1", "member", map[string]any{"name": "Mine", "owner_id": "t2"})
	if c, _ := a.b.Customer(ctx, "t2"); c.Name == "Mine" {
		t.Fatal("body chose the owner")
	}
}

func TestAdminMoneyNeedsSudo(t *testing.T) {
	a := newAPI(t)
	a.customer(t, "t1")
	if _, err := a.b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	a.pay.SetNext(billing.ChargePending)
	a.clock.Advance(31 * day)
	a.round(t)
	inv := a.invoices(t, "t1")[0].ID
	money := []struct {
		path string
		body any
	}{
		{"/admin/billing/customers/t1/credits", map[string]any{"amount": 100, "reason": "Sorry"}},
		{"/admin/billing/customers/t1/charges", map[string]any{"description": "Setup", "amount": 500}},
		{"/admin/billing/coupons", map[string]any{"code": "WELCOME10", "percent_off": 10, "duration": "once"}},
		{"/admin/billing/invoices/" + inv + "/mark-paid", map[string]any{"reference": "TED 1"}},
		{"/admin/billing/invoices/" + inv + "/refund", map[string]any{"amount": 100}},
	}
	for _, m := range money {
		if r := a.do(t, "POST", m.path, "staff", "admin", m.body); r.status != 403 || r.code() != "REAUTH_REQUIRED" {
			t.Fatalf("%s without sudo: %d %s", m.path, r.status, r.raw)
		}
		if r := a.do(t, "POST", m.path, "staff", "member", m.body, true); r.status != 403 {
			t.Fatalf("%s as member: %d", m.path, r.status)
		}
		if r := a.do(t, "POST", m.path, "staff", "admin", m.body, true); r.status >= 300 {
			t.Fatalf("%s: %d %s", m.path, r.status, r.raw)
		}
	}
	if r := a.do(t, "POST", "/admin/billing/invoices/"+inv+"/void", "staff", "admin", nil, true); r.status != 409 {
		t.Fatalf("void a paid invoice: %d %s", r.status, r.raw)
	}
	if _, err := a.b.DeliverEvents(ctx); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range a.store.Events() {
		if e.Type == billing.EventAudit && strings.Contains(string(e.Data), `"actor":"staff:staff"`) {
			n++
		}
	}
	if n != 5 {
		t.Fatalf("%d audit events", n)
	}
	if r := a.do(t, "PUT", "/admin/billing/customers/t1/spend-limit", "staff", "admin", map[string]any{"amount": 50_00}); r.status != 200 {
		t.Fatalf("spend limit %d %s", r.status, r.raw)
	}
	if r := a.do(t, "PUT", "/admin/billing/customers/t1/status", "staff", "admin", map[string]any{"status": "suspended"}); r.status != 403 || r.code() != "REAUTH_REQUIRED" {
		t.Fatalf("status without sudo %d %s", r.status, r.raw)
	}
	if r := a.do(t, "PUT", "/admin/billing/customers/t1/status", "staff", "admin", map[string]any{"status": "suspended"}, true); r.status != 200 {
		t.Fatalf("status %d %s", r.status, r.raw)
	}
	if st, _ := a.b.StatusOf(ctx, "t1"); st.CustomerStatus != "suspended" {
		t.Fatalf("status after suspension: %+v", st)
	}
	if r := a.do(t, "PUT", "/admin/billing/customers/t1/status", "staff", "admin", map[string]any{"status": "gone"}, true); r.status != 422 {
		t.Fatalf("invalid status %d %s", r.status, r.raw)
	}
	if r := a.do(t, "GET", "/admin/billing/customers/nobody", "staff", "admin", nil); r.status != 404 {
		t.Fatalf("unknown customer %d", r.status)
	}
}

func TestEntitlements(t *testing.T) {
	a := newAPI(t)
	// No customer: the default plan.
	r := a.do(t, "POST", "/projects", "t1", "member", nil)
	if r.status != 403 || r.code() != "PLAN_LIMIT_REACHED" || r.body["plan"] != "basic" {
		t.Fatalf("free limit %d %s", r.status, r.raw)
	}
	if r = a.do(t, "GET", "/sso", "t1", "member", nil); r.status != 403 || r.code() != "PLAN_UPGRADE_REQUIRED" || r.body["plan"] != "pro" {
		t.Fatalf("free sso %d %s", r.status, r.raw)
	}
	a.customer(t, "t1")
	if _, err := a.b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	if r = a.do(t, "POST", "/projects", "t1", "member", nil); r.status != 201 {
		t.Fatalf("basic: 2 of 3 projects %d %s", r.status, r.raw)
	}
	if _, err := a.b.ChangePlan(ctx, "t1", "pro", billing.Month); err != nil {
		t.Fatal(err)
	}
	if r = a.do(t, "GET", "/sso", "t1", "member", nil); r.status != 200 {
		t.Fatalf("pro sso %d %s", r.status, r.raw)
	}
	a.pay.SetNext(billing.ChargeFailed)
	a.clock.Advance(31 * day)
	a.round(t)
	if r = a.do(t, "GET", "/app", "t1", "member", nil); r.status != 200 {
		t.Fatalf("past due keeps access (grace): %d", r.status)
	}
	for _, d := range []int{1, 3, 5, 7} {
		a.clock.Advance(dayN(d))
		a.round(t)
	}
	if r = a.do(t, "GET", "/app", "t1", "member", nil); r.status != 402 || r.code() != "PAYMENT_REQUIRED" {
		t.Fatalf("suspended %d %s", r.status, r.raw)
	}
}

func TestTelemetry(t *testing.T) {
	m := &meter{c: map[string]int64{}}
	nitrodomain.SetDefaultMeter(m)
	defer nitrodomain.SetDefaultMeter(nil)
	k := newKit(t)
	k.customer(t, "t1")
	if _, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	k.clock.Advance(31 * day)
	k.round(t)
	for name, want := range map[string]int64{"billing.invoices.issued{currency=BRL}": 1, "billing.charges{result=paid}": 1,
		"billing.revenue{currency=BRL}": 20_00, "billing.round.duration_ms": 1} {
		if got := m.get(name); got != want {
			t.Errorf("%s = %d, want %d (%v)", name, got, want, m.c)
		}
	}
}

func dayN(n int) time.Duration { return time.Duration(n) * day }

type meter struct {
	mu sync.Mutex
	c  map[string]int64
}

func (m *meter) get(k string) int64 { m.mu.Lock(); defer m.mu.Unlock(); return m.c[k] }
func (m *meter) add(k string, v int64) {
	m.mu.Lock()
	m.c[k] += v
	m.mu.Unlock()
}
func (m *meter) Counter(n string) nitrodomain.Counter     { return mcounter{m, n} }
func (m *meter) Histogram(n string) nitrodomain.Histogram { return mhist{m, n} }
func (m *meter) Gauge(string) nitrodomain.Gauge           { return nitrodomain.NopMeter().Gauge("") }

type mcounter struct {
	m *meter
	n string
}

func (c mcounter) Add(v int64, attrs ...string) { c.m.add(c.n+"{"+strings.Join(attrs, "=")+"}", v) }

type mhist struct {
	m *meter
	n string
}

func (h mhist) Record(float64, ...string) { h.m.add(h.n, 1) }

func TestInvoiceHTMLEscapes(t *testing.T) {
	k := newKit(t)
	now := k.clock.Now()
	page, err := k.b.RenderInvoice(&billing.Invoice{Number: "INV-1", Currency: "BRL", Status: billing.InvoiceOpen, CreatedAt: now,
		DueAt: now, PeriodStart: now, PeriodEnd: now.Add(day), PaymentURL: "javascript:alert(1)", Total: 1,
		Lines: []billing.Line{{Description: `<script>alert(1)</script>`, QuantityMilli: 1500, Amount: 1}}},
		&billing.Customer{Name: `"><img src=x onerror=alert(1)>`, TaxID: "123"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	for _, bad := range []string{"<script>alert", "<img src=x", "javascript:"} {
		if strings.Contains(s, bad) {
			t.Fatalf("unescaped %q", bad)
		}
	}
	if !strings.Contains(s, "1.5") || !strings.Contains(s, "BRL 0.01") || strings.Contains(s, "Pay this invoice") {
		t.Fatal(s)
	}
}
