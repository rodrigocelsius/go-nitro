package main

// Harness of the security suites (docs/security/threat-model-modules.md): the whole app,
// built by build() exactly as main does, served on loopback, with a test
// SMTP server receiving the e-mails identity sends through notify. Every
// suite runs on SQLite; with NITRO_TEST_POSTGRES_URL also on Postgres (one
// fresh schema per app).

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	billingsql "github.com/rodrigocelsius/go-nitro/modules/billing/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/notifytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"

	"github.com/rodrigocelsius/go-nitro/examples/apps/saas/v3/internal/config"
)

const pw = "correct horse battery staple"

// engines the suites run on: sqlite always, postgresql when configured.
func engines(t *testing.T) []string {
	out := []string{"sqlite"}
	if os.Getenv("NITRO_TEST_POSTGRES_URL") != "" {
		out = append(out, "postgresql")
	}
	return out
}

// eachEngine runs fn once per engine as a subtest.
func eachEngine(t *testing.T, fn func(t *testing.T, engine string)) {
	for _, e := range engines(t) {
		t.Run(e, func(t *testing.T) { fn(t, e) })
	}
}

type envOpts struct {
	// production turns off every *_DEVELOPMENT flag (https only, no private
	// receivers) and uses NITRO_ENV=production.
	production bool
	// ipRate is IDENTITY_IP_RATE_LIMIT (default: high, so the suites can
	// sign many users up from 127.0.0.1).
	ipRate int
	// extra env vars.
	vars map[string]string
}

type env struct {
	t     *testing.T
	s     *server
	db    *sqladapter.DB
	base  string
	smtp  *notifytest.SMTPServer
	vars  map[string]string
	users map[string]*client
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// newEnv builds and serves the app on engine.
func newEnv(t *testing.T, engine string, o envOpts) *env {
	t.Helper()
	smtp := notifytest.NewSMTPServer(t, false, false)
	dev := "true"
	nitroEnv := "development"
	appURL := "http://localhost:8080"
	if o.production {
		dev, nitroEnv, appURL = "false", "production", "https://app.example.com"
	}
	if o.ipRate == 0 {
		o.ipRate = 100_000
	}
	vars := map[string]string{
		"NITRO_ENV":              nitroEnv,
		"NITRO_OTEL":             "0",
		"NITRO_DB_QUIET":         "1",
		"IDENTITY_SECRET":        randHex(32),
		"IDENTITY_APP_URL":       appURL,
		"IDENTITY_DEVELOPMENT":   "true", // plain-HTTP cookies on the loopback test server
		"IDENTITY_IP_RATE_LIMIT": fmt.Sprint(o.ipRate),
		"SMTP_URL":               fmt.Sprintf("smtp://127.0.0.1:%d", smtp.Port()),
		"SMTP_FROM":              "app@example.com",
		"NOTIFY_SECRET":          randHex(32),
		"NOTIFY_DEVELOPMENT":     dev,
		"NOTIFY_APP_URL":         appURL,
		"WEBHOOKS_SECRET":        randHex(32),
		"WEBHOOKS_DEVELOPMENT":   dev,
		"WEBHOOKS_SCHEDULE":      "1s,1s",
		"BILLING_CURRENCY":       "BRL",
		"BILLING_APP_URL":        appURL,
		"BILLING_DEVELOPMENT":    dev,
		"BILLING_MANUAL_SECRET":  randHex(32),
	}
	for k, v := range o.vars {
		vars[k] = v
	}
	for k, v := range vars {
		t.Setenv(k, v)
	}
	cfg, err := nitro.ConfigOf[config.Config]()
	if err != nil {
		t.Fatal(err)
	}
	db := openDB(t, engine)
	s := build(cfg, db)
	e := &env{t: t, s: s, db: db, smtp: smtp, vars: vars, users: map[string]*client{}}
	e.base = serve(t, s.app)
	return e
}

func openDB(t *testing.T, engine string) *sqladapter.DB {
	t.Helper()
	ctx := context.Background()
	if engine == "sqlite" {
		db, err := sqladapter.Open(ctx, "sqlite", "file:"+filepath.Join(t.TempDir(), "app.db")+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		return db
	}
	raw := os.Getenv("NITRO_TEST_POSTGRES_URL")
	admin, err := sqladapter.Open(ctx, "postgresql", raw)
	if err != nil {
		t.Fatal(err)
	}
	schema := "s2_" + randHex(6)
	if _, err := billingsql.StdDB(admin).ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = billingsql.StdDB(admin).ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := sqladapter.Open(ctx, "postgresql", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func serve(t *testing.T, app *nitro.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = app.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = app.Shutdown()
		_ = ln.Close()
		<-done
	})
	return "http://" + ln.Addr().String()
}

// flush delivers what is pending: identity's mails, notify's queue,
// billing's events and the webhooks.
func (e *env) flush() {
	e.t.Helper()
	ctx := context.Background()
	for range 3 {
		e.s.id.Flush()
		if _, err := e.s.b.DeliverEvents(ctx); err != nil {
			e.t.Fatalf("billing events: %v", err)
		}
		if _, err := e.s.ntf.Flush(ctx); err != nil {
			e.t.Fatalf("notify flush: %v", err)
		}
		if _, err := e.s.wh.Flush(ctx); err != nil {
			e.t.Fatalf("webhooks flush: %v", err)
		}
	}
}

// mails returns the parsed e-mails sent to addr so far.
func (e *env) mails(addr string) []notifytest.ParsedMail {
	var out []notifytest.ParsedMail
	for _, m := range e.smtp.Messages() {
		if strings.EqualFold(m.To, addr) {
			out = append(out, notifytest.ParseMail(e.t, m.Data))
		}
	}
	return out
}

var tokenRE = regexp.MustCompile(`/([a-z-]+)\?token=([A-Za-z0-9_\-.~%]+)`)

// token waits for an e-mail to addr whose text has a link to page (the last
// path segment) with a token and returns the newest token. The page matters: a
// background worker may still hold the newest e-mail, and an older one, to
// another page, has a token too.
func (e *env) token(addr, page string) string {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		e.flush()
		ms := e.mails(addr)
		for i := len(ms) - 1; i >= 0; i-- {
			if m := tokenRE.FindStringSubmatch(ms[i].Text); m != nil && m[1] == page {
				tok, _ := url.QueryUnescape(m[2])
				return tok
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("no e-mail with a %s token to %s", page, addr)
	return ""
}

// client calls the app with a bearer token.
type client struct {
	e       *env
	email   string
	token   string
	refresh string
	org     string
	hdr     map[string]string
}

type reply struct {
	status int
	header http.Header
	raw    []byte
	body   map[string]any
}

func (r *reply) str(key string) string {
	s, _ := r.body[key].(string)
	return s
}

func (r *reply) code() string { return r.str("code") }

func (r *reply) obj(key string) map[string]any {
	m, _ := r.body[key].(map[string]any)
	return m
}

func (r *reply) String() string { return fmt.Sprintf("%d %s", r.status, r.raw) }

func (e *env) anon() *client { return &client{e: e, hdr: map[string]string{}} }

// send issues a request; body is JSON-encoded unless it is []byte, string
// or nil.
func (c *client) send(method, path string, body any, headers ...string) *reply {
	c.e.t.Helper()
	r, err := c.try(method, path, body, headers...)
	if err != nil {
		c.e.t.Fatalf("%s %s: %v", method, path, err)
	}
	return r
}

// try is send returning transport errors (a connection the server closed).
func (c *client) try(method, path string, body any, headers ...string) (*reply, error) {
	c.e.t.Helper()
	var rdr io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rdr = bytes.NewReader(b)
	case string:
		rdr = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			c.e.t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.e.base+path, rdr)
	if err != nil {
		c.e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, v := range c.hdr {
		req.Header.Set(k, v)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	r := &reply{status: resp.StatusCode, header: resp.Header, raw: raw}
	if len(raw) > 0 && raw[0] == '{' {
		_ = json.Unmarshal(raw, &r.body)
	}
	return r, nil
}

// must fails the test unless the reply is 2xx.
func (r *reply) must(t *testing.T, what string) *reply {
	t.Helper()
	if r.status < 200 || r.status > 299 {
		t.Fatalf("%s: %s", what, r)
	}
	return r
}

// user signs up email (verified through the e-mail notify delivers) and
// signs in with a bearer token.
func (e *env) user(email string) *client {
	e.t.Helper()
	c := e.anon()
	c.email = email
	c.send("POST", "/auth/register", map[string]any{"email": email, "password": pw, "name": strings.Split(email, "@")[0]}).must(e.t, "register "+email)
	c.send("POST", "/auth/verify-email", map[string]any{"token": e.token(email, "verify-email")}).must(e.t, "verify "+email)
	c.login()
	e.users[email] = c
	return c
}

func (c *client) login() {
	c.e.t.Helper()
	r := c.send("POST", "/auth/login", map[string]any{"email": c.email, "password": pw, "mode": "token"}).must(c.e.t, "login "+c.email)
	c.token, c.refresh = r.str("access_token"), r.str("refresh_token")
	if c.token == "" {
		c.e.t.Fatalf("login %s: no token: %s", c.email, r)
	}
	if c.org != "" {
		c.switchTo(c.org)
	}
}

// newOrg creates an organization (the caller becomes its owner) and acts in it.
func (c *client) newOrg(name string) string {
	c.e.t.Helper()
	r := c.send("POST", "/auth/orgs", map[string]any{"name": name}).must(c.e.t, "create org")
	id, _ := r.obj("org")["id"].(string)
	c.switchTo(id)
	return id
}

func (c *client) switchTo(org string) {
	c.e.t.Helper()
	r := c.send("POST", "/auth/tenant", map[string]any{"tenant_id": org}).must(c.e.t, "switch tenant")
	if tok := r.str("access_token"); tok != "" {
		c.token = tok
	}
	c.org = org
}

// sudo confirms the password (money actions, API keys).
func (c *client) sudo() {
	c.e.t.Helper()
	c.send("POST", "/auth/confirm-password", map[string]any{"password": pw}).must(c.e.t, "confirm password")
}

// invite brings email into the owner's org with role and returns the new
// member, signed in and acting in the org.
func (e *env) invite(owner *client, email, role string) *client {
	e.t.Helper()
	m := e.user(email)
	owner.sudo()
	owner.send("POST", "/auth/orgs/"+owner.org+"/invitations", map[string]any{"email": email, "role": role}).must(e.t, "invite")
	m.send("POST", "/auth/invitations/accept", map[string]any{"token": e.token(email, "accept")}).must(e.t, "accept invitation")
	m.switchTo(owner.org)
	return m
}

// apiKey mints an API key of the owner's org with perms.
func (e *env) apiKey(owner *client, perms ...string) *client {
	e.t.Helper()
	owner.sudo()
	r := owner.send("POST", "/auth/orgs/"+owner.org+"/api-keys", map[string]any{"name": "ci", "permissions": perms}).must(e.t, "api key")
	k := e.anon()
	k.token, _ = r.obj("api_key")["secret"].(string)
	k.org = owner.org
	return k
}

func netListen() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }

// eventually flushes until cond holds or 10s pass.
func (e *env) eventually(cond func() bool) bool {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		e.flush()
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}
