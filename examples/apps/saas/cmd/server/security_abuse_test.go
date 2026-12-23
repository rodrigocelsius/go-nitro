package main

// T-19 (slow and huge receivers) and T-20 (limits): what one tenant, user
// or anonymous caller can consume.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

// openStream opens GET /notifications/stream and returns its status; the
// connection stays open until the test ends.
func (c *client) openStream(t *testing.T) int {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", c.e.base+"/notifications/stream", nil)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp.StatusCode
}

// TestLimits (T-20): endpoints per tenant, pagination, feed streams per
// recipient, e-mails per recipient, login and coupon guessing, reset mails
// per address.
func TestLimits(t *testing.T) {
	e := newEnv(t, "sqlite", envOpts{vars: map[string]string{
		"WEBHOOKS_MAX_ENDPOINTS": "3", "NOTIFY_MAX_STREAMS": "2", "NOTIFY_RATE_LIMIT": "3",
	}})
	ctx := context.Background()
	a := e.user("ana@example.com")
	a.newOrg("Acme")

	for i := range 3 {
		a.send("POST", "/webhooks/endpoints", map[string]any{"url": fmt.Sprintf("http://127.0.0.1:9/h%d", i)}).must(t, "endpoint")
	}
	if r := a.send("POST", "/webhooks/endpoints", map[string]any{"url": "http://127.0.0.1:9/h4"}); r.status < 400 || r.status >= 500 {
		t.Errorf("fourth endpoint (max 3) → %s", r)
	}

	for _, path := range []string{"/webhooks/messages", "/billing/invoices", "/notifications", "/notifications/deliveries", "/auth/me/activity"} {
		for _, q := range []string{"limit=100000000", "limit=-1", "limit=abc", "limit=0", "cursor=" + strings.Repeat("x", 5000), "before=%00", "since=yesterday"} {
			if r := a.send("GET", path+"?"+q, nil); r.status >= 500 {
				t.Errorf("GET %s?%.40s → %s", path, q, r)
			}
		}
	}

	if s := a.openStream(t); s != 200 {
		t.Fatalf("first stream → %d", s)
	}
	if s := a.openStream(t); s != 200 {
		t.Fatalf("second stream → %d", s)
	}
	if s := a.openStream(t); s != 429 {
		t.Errorf("third stream (max 2) → %d, want 429", s)
	}

	acc, _ := e.s.id.AccountByEmail(ctx, a.email)
	before := len(e.mails(a.email))
	// Sent all at once and flushed by 8 workers: the limit holds (F6).
	for i := range 12 {
		if _, err := e.s.ntf.Send(ctx, "example.created", []nitronotify.Recipient{{ID: acc.ID, TenantID: a.org, Email: a.email}},
			map[string]any{"id": fmt.Sprint(i), "name": "x"}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { _, _ = e.s.ntf.Flush(ctx) })
	}
	wg.Wait()
	e.flush()
	if got := len(e.mails(a.email)) - before; got > 3 {
		t.Errorf("%d e-mails of example.created in the window, want at most 3 (NOTIFY_RATE_LIMIT)", got)
	}

	// Coupon guessing is limited per owner.
	a.send("POST", "/billing/subscription", map[string]any{"plan": "pro"}).must(t, "subscribe")
	limited := false
	for i := range 15 {
		r := a.send("POST", "/billing/coupon", map[string]any{"code": fmt.Sprintf("GUESS%02d", i)})
		if r.status == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Error("15 coupon guesses were not limited")
	}

	// Login: the account locks after repeated failures, even with the right
	// password afterwards; the answer does not reveal whether it exists.
	locked := false
	for range 20 {
		r := e.anon().send("POST", "/auth/login", map[string]any{"email": a.email, "password": "wrong password!!", "mode": "token"})
		if r.status == 429 {
			locked = true
			break
		}
	}
	if !locked {
		t.Error("20 wrong passwords did not lock the login")
	}
	if r := e.anon().send("POST", "/auth/login", map[string]any{"email": a.email, "password": pw, "mode": "token"}); r.status != 429 {
		t.Errorf("right password while locked → %s", r)
	}

	// Reset e-mails per address are capped.
	before = len(e.mails("bia@example.com"))
	e.user("bia@example.com")
	for range 15 {
		e.anon().send("POST", "/auth/password/forgot", map[string]any{"email": "bia@example.com"})
	}
	e.flush()
	if n := len(e.mails("bia@example.com")) - before; n > 6 {
		t.Errorf("%d e-mails to one address after 15 resets", n)
	}
}

// TestIPRateLimit (T-20): one client IP is limited on the public identity
// routes.
func TestIPRateLimit(t *testing.T) {
	e := newEnv(t, "sqlite", envOpts{ipRate: 10})
	limited := false
	for i := range 30 {
		r := e.anon().send("POST", "/auth/login", map[string]any{"email": fmt.Sprintf("n%d@example.com", i), "password": "x", "mode": "token"})
		if r.status == 429 {
			limited = true
			if r.header.Get("Retry-After") == "" {
				t.Error("429 without Retry-After")
			}
			break
		}
	}
	if !limited {
		t.Error("30 logins from one IP were not limited (IDENTITY_IP_RATE_LIMIT=10)")
	}
}

// TestSlowAndHugeReceivers (T-19): a receiver that stalls is cut off at
// WEBHOOKS_TIMEOUT and one that answers 10 MiB is read up to MaxResponse.
func TestSlowAndHugeReceivers(t *testing.T) {
	e := newEnv(t, "sqlite", envOpts{vars: map[string]string{"WEBHOOKS_TIMEOUT": "1s"}})
	ctx := context.Background()
	slow := http.NewServeMux()
	slow.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
		case <-r.Context().Done():
		}
	})
	slow.HandleFunc("/drip", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		for range 50 {
			_, _ = w.Write([]byte("x"))
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	})
	slow.HandleFunc("/huge", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		chunk := []byte(strings.Repeat("A", 64<<10))
		for range 160 { // 10 MiB
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	srv := &http.Server{Handler: slow}
	base := serveHTTP(t, srv)

	a := e.user("ana@example.com")
	a.newOrg("Acme")
	for _, p := range []string{"/slow", "/drip", "/huge"} {
		a.send("POST", "/webhooks/endpoints", map[string]any{"url": base + p}).must(t, "endpoint "+p)
	}
	msg, err := e.s.wh.Publish(ctx, a.org, "example.created", map[string]any{"id": "ex_1"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	e.flush()
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("one round of deliveries took %v with WEBHOOKS_TIMEOUT=1s", d)
	}
	// The app's own dispatcher may hold one of them past Flush: wait for it.
	var list []any
	if !e.eventually(func() bool {
		r := a.send("GET", "/webhooks/messages/"+msg.ID+"/attempts", nil).must(t, "attempts")
		list, _ = r.body["attempts"].([]any)
		return len(list) >= 3
	}) {
		t.Fatalf("attempts: %d of 3", len(list))
	}
	for _, x := range list {
		m, _ := x.(map[string]any)
		if resp, _ := m["response"].(string); len(resp) > 64<<10 {
			t.Errorf("stored %d bytes of a receiver's answer", len(resp))
		}
		if lat, _ := m["latency_ms"].(float64); lat > 3000 {
			t.Errorf("attempt took %vms: %v", lat, m["error"])
		}
	}
}

func serveHTTP(t *testing.T, srv *http.Server) string {
	t.Helper()
	ln, err := netListen()
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String()
}
