package notify_test

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/notifytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// serve mounts k under /notifications; X-Tenant and X-User say who calls.
func serve(t *testing.T, k *notifytest.Kit, opts ...notify.MountOption) string {
	t.Helper()
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.Mount(app, "/notifications", append([]notify.MountOption{notify.RecipientOf(func(c *nitro.Ctx) (string, string, error) {
		u := c.Header("X-User")
		if u == "" {
			return "", "", notify.ErrUnauthenticated
		}
		return c.Header("X-Tenant"), u, nil
	})}, opts...)...)
	base := notifytest.Serve(t, app)
	t.Cleanup(k.CloseStreams) // runs before the server's shutdown
	return base
}

func as(t *testing.T, base, tenant, user string) *notifytest.Client {
	c := notifytest.NewClient(t, base)
	c.Headers["X-Tenant"], c.Headers["X-User"] = tenant, user
	return c
}

func TestMountNeedsRecipientOf(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Mount without RecipientOf did not panic")
		}
	}()
	kit(t).Mount(nitro.New(nitro.Config{DisableTelemetry: true}), "/notifications")
}

func items(r *notifytest.Reply) []map[string]any {
	var out []map[string]any
	list, _ := r.Body["items"].([]any)
	for _, x := range list {
		out = append(out, x.(map[string]any))
	}
	return out
}

func TestFeedAPI(t *testing.T) {
	k := kit(t)
	base := serve(t, k)
	for i := range 5 {
		inv := sampleInvoice
		inv.Number = fmt.Sprint(i)
		if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), inv, notify.Tenant("t1"), notify.Via(notify.InApp)); err != nil {
			t.Fatal(err)
		}
		k.Clock.Advance(time.Second)
	}
	ana := as(t, base, "t1", "ana")
	r := ana.Do("GET", "/notifications/?limit=3", nil)
	if r.Status != 200 || len(items(r)) != 3 || items(r)[0]["title"] != "Invoice 4 paid" || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("feed %d %s", r.Status, r.Raw)
	}
	if _, leaked := items(r)[0]["recipient_id"]; leaked {
		t.Fatal("recipient id in the feed")
	}
	next := ana.Do("GET", "/notifications/?limit=3&cursor="+url.QueryEscape(r.Str("next")), nil)
	if len(items(next)) != 2 || next.Str("next") != "" {
		t.Fatalf("next page %s", next.Raw)
	}
	if r := ana.Do("GET", "/notifications/?cursor=%%%", nil); r.Status != 422 && r.Status != 400 {
		t.Fatalf("bad cursor %d", r.Status)
	}
	if r := ana.Do("GET", "/notifications/unread-count", nil); r.Body["count"] != float64(5) {
		t.Fatalf("count %s", r.Raw)
	}
	id := items(r)[0]["id"].(string)
	// Another user, or the same user in another tenant, sees nothing of it.
	for _, other := range []*notifytest.Client{as(t, base, "t1", "bia"), as(t, base, "t2", "ana")} {
		if r := other.Do("POST", "/notifications/"+id+"/read", nil); r.Status != 404 {
			t.Fatalf("foreign read %d", r.Status)
		}
		if r := other.Do("DELETE", "/notifications/"+id, nil); r.Status != 404 {
			t.Fatalf("foreign archive %d", r.Status)
		}
		if r := other.Do("GET", "/notifications/", nil); len(items(r)) != 0 {
			t.Fatalf("foreign feed %s", r.Raw)
		}
	}
	if r := notifytest.NewClient(t, base).Do("GET", "/notifications/", nil); r.Status != 401 {
		t.Fatalf("anonymous %d", r.Status)
	}
	if r := ana.Do("POST", "/notifications/"+id+"/read", nil); r.Status != 204 {
		t.Fatalf("read %d", r.Status)
	}
	if r := ana.Do("GET", "/notifications/?unread=true", nil); len(items(r)) != 4 {
		t.Fatalf("unread %s", r.Raw)
	}
	if r := ana.Do("DELETE", "/notifications/"+id, nil); r.Status != 204 {
		t.Fatalf("archive %d", r.Status)
	}
	if r := ana.Do("POST", "/notifications/read-all", nil); r.Body["updated"] != float64(4) {
		t.Fatalf("read-all %s", r.Raw)
	}
	if r := ana.Do("GET", "/notifications/", nil); len(items(r)) != 4 {
		t.Fatalf("archived still listed %s", r.Raw)
	}
}

func TestPreferencesAPI(t *testing.T) {
	k := kit(t)
	base := serve(t, k)
	ana := as(t, base, "", "ana")
	r := ana.Do("GET", "/notifications/preferences", nil)
	if r.Status != 200 || !strings.Contains(string(r.Raw), `"category":"security","required":true,"channels":[{"channel":"mail","enabled":true,"locked":true}]`) {
		t.Fatalf("prefs %s", r.Raw)
	}
	off := map[string]any{"preferences": []map[string]any{{"category": "billing", "channel": "mail", "enabled": false}}}
	if r := ana.Do("PUT", "/notifications/preferences", off); r.Status != 200 || !strings.Contains(string(r.Raw), `{"channel":"mail","enabled":false,"locked":false}`) {
		t.Fatalf("set %d %s", r.Status, r.Raw)
	}
	for _, bad := range []map[string]any{
		{"category": "security", "channel": "mail", "enabled": false},
		{"category": "nope", "channel": "mail", "enabled": false},
		{"category": "billing", "channel": "sms", "enabled": false},
	} {
		if r := ana.Do("PUT", "/notifications/preferences", map[string]any{"preferences": []any{bad}}); r.Status != 422 {
			t.Fatalf("%v accepted: %d", bad, r.Status)
		}
	}
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	if len(k.Mailer.Emails()) != 0 {
		t.Fatal("mail sent after opting out")
	}
}

func TestUnsubscribe(t *testing.T) {
	k := kit(t)
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.Mount(app, "/me/alerts", notify.RecipientOf(func(*nitro.Ctx) (string, string, error) { return "", "", notify.ErrUnauthenticated }))
	base := notifytest.Serve(t, app)
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice, notify.Tenant("t1"), notify.Via(notify.Mail)); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	link := k.Mailer.Emails()[0].Unsubscribe
	if !strings.HasPrefix(link, "https://app.example.com/me/alerts/unsubscribe?token=") {
		t.Fatalf("link %q", link)
	}
	path := strings.TrimPrefix(link, "https://app.example.com")
	c := notifytest.NewClient(t, base)
	// GET only asks: mail scanners open links.
	r := c.Do("GET", path, nil)
	if r.Status != 200 || !strings.Contains(string(r.Raw), `<form method="post">`) || r.Header.Get("Content-Security-Policy") == "" {
		t.Fatalf("page %d %s", r.Status, r.Raw)
	}
	if p, _ := k.Store().Preferences(bg, "t1", "ana"); len(p) != 0 {
		t.Fatal("GET changed preferences")
	}
	// The one-click POST of RFC 8058.
	r = c.Do("POST", path, "List-Unsubscribe=One-Click", "Content-Type", "application/x-www-form-urlencoded")
	if r.Status != 200 || !strings.Contains(string(r.Raw), "billing") {
		t.Fatalf("post %d %s", r.Status, r.Raw)
	}
	if p, _ := k.Store().Preferences(bg, "t1", "ana"); len(p) != 1 || p[0].Enabled || p[0].Channel != notify.Mail {
		t.Fatalf("prefs %+v", p)
	}
	if k.Events.Count(notify.EventUnsubscribed) != 1 {
		t.Fatal("no unsubscribed event")
	}
	for _, bad := range []string{"", "x.y", strings.Replace(path, "token=", "token=A", 1)} {
		if r := c.Do("POST", "/me/alerts/unsubscribe?token="+url.QueryEscape(bad), ""); r.Status != 400 {
			t.Fatalf("bad token %q: %d", bad, r.Status)
		}
	}
	// A token of a Required category is refused even if forged by the app.
	tok := k.UnsubscribeToken("t1", "ana", "security")
	if r := c.Do("POST", "/me/alerts/unsubscribe?token="+url.QueryEscape(tok), ""); r.Status != 400 {
		t.Fatalf("required category unsubscribed: %d", r.Status)
	}
	// Reflected input is escaped.
	tok = k.UnsubscribeToken("t1", "ana", "<script>")
	if r := c.Do("GET", "/me/alerts/unsubscribe?token="+url.QueryEscape(tok), nil); strings.Contains(string(r.Raw), "<script>") {
		t.Fatal("category not escaped")
	}
}

type sseEvent struct{ name, data string }

func openStream(t *testing.T, base, tenant, user string) (<-chan sseEvent, *http.Response) {
	t.Helper()
	req, _ := http.NewRequest("GET", base+"/notifications/stream", nil)
	req.Header.Set("X-Tenant", tenant)
	req.Header.Set("X-User", user)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	out := make(chan sseEvent, 32)
	if resp.StatusCode != 200 {
		close(out)
		return out, resp
	}
	go func() {
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.name = line[7:]
			case strings.HasPrefix(line, "data: "):
				ev.data += line[6:]
			case line == "" && ev.name != "":
				out <- ev
				ev = sseEvent{}
			}
		}
	}()
	t.Cleanup(func() { resp.Body.Close() })
	return out, resp
}

func next(t *testing.T, ch <-chan sseEvent, name string) sseEvent {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed waiting for %s", name)
			}
			if ev.name == name {
				return ev
			}
		case <-timeout:
			t.Fatalf("no %s event", name)
		}
	}
}

func TestStream(t *testing.T) {
	k := kit(t, notify.WithClock(time.Now))
	base := serve(t, k, notify.StreamTiming(50*time.Millisecond, time.Minute))
	ana, _ := openStream(t, base, "t1", "ana")
	if ev := next(t, ana, "unread_count"); ev.data != `{"count":0}` {
		t.Fatalf("first %+v", ev)
	}
	bia, _ := openStream(t, base, "t1", "bia")
	next(t, bia, "unread_count")
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice, notify.Tenant("t1"), notify.Via(notify.InApp)); err != nil {
		t.Fatal(err)
	}
	ev := next(t, ana, "notification")
	if !strings.Contains(ev.data, `"title":"Invoice 42 paid"`) {
		t.Fatalf("item %+v", ev)
	}
	if ev := next(t, ana, "unread_count"); ev.data != `{"count":1}` {
		t.Fatalf("count %+v", ev)
	}
	next(t, ana, "ping")
	// bia hears nothing of ana's.
	select {
	case ev := <-bia:
		if ev.name == "notification" {
			t.Fatal("bia got ana's notification")
		}
	case <-time.After(100 * time.Millisecond):
	}
	// Too many streams.
	for range 4 {
		openStream(t, base, "t1", "ana")
	}
	time.Sleep(50 * time.Millisecond)
	if _, resp := openStream(t, base, "t1", "ana"); resp.StatusCode != 429 {
		t.Fatalf("6th stream: %d", resp.StatusCode)
	}
}

// memRelay is an in-process Relay shared by "replicas".
type memRelay struct {
	mu   sync.Mutex
	subs []func([]byte)
}

func (r *memRelay) Publish(_ context.Context, msg []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, fn := range r.subs {
		fn(msg)
	}
	return nil
}

func (r *memRelay) Subscribe(ctx context.Context, fn func([]byte)) error {
	r.mu.Lock()
	r.subs = append(r.subs, fn)
	r.mu.Unlock()
	<-ctx.Done()
	return nil
}

func TestRelayAcrossReplicas(t *testing.T) {
	relay := &memRelay{}
	store := notify.NewMemoryStore()
	web := kit(t, notify.WithStore(store), notify.WithRelay(relay), notify.WithClock(time.Now))
	worker := kit(t, notify.WithStore(store), notify.WithRelay(relay), notify.WithClock(time.Now))
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	go func() { _ = web.Start(ctx) }()
	time.Sleep(50 * time.Millisecond)
	base := serve(t, web)
	ana, _ := openStream(t, base, "t1", "ana")
	next(t, ana, "unread_count")
	// The other replica sends: the stream on this one hears it.
	if _, err := worker.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice, notify.Tenant("t1"), notify.Via(notify.InApp)); err != nil {
		t.Fatal(err)
	}
	if ev := next(t, ana, "notification"); !strings.Contains(ev.data, "Invoice 42") {
		t.Fatalf("relayed %+v", ev)
	}
}

// meter captures counters and histograms.
type meter struct {
	mu sync.Mutex
	c  map[string]int64
	h  map[string]int
}

func (m *meter) Counter(name string) domain.Counter     { return counter{m, name} }
func (m *meter) Histogram(name string) domain.Histogram { return histogram{m, name} }
func (m *meter) Gauge(string) domain.Gauge              { return domain.NopMeter().Gauge("") }

type counter struct {
	m    *meter
	name string
}

func (c counter) Add(v int64, attrs ...string) {
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	c.m.c[c.name+"{"+strings.Join(attrs, ",")+"}"] += v
}

type histogram struct {
	m    *meter
	name string
}

func (h histogram) Record(float64, ...string) {
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	h.m.h[h.name]++
}

func TestTelemetry(t *testing.T) {
	m := &meter{c: map[string]int64{}, h: map[string]int{}}
	domain.SetDefaultMeter(m)
	defer domain.SetDefaultMeter(nil)
	k := kit(t)
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.c["notify.sent{type,invoice.paid}"] != 1 || m.c["notify.deliveries{channel,mail,result,sent}"] != 1 ||
		m.h["notify.queue.delay_ms"] != 1 || m.h["notify.deliver.latency_ms"] != 1 {
		t.Fatalf("metrics %v %v", m.c, m.h)
	}
}

// TestStreamCheck: once the caller's check fails (logout, account
// disabled) the stream sends an error and ends at the next heartbeat.
func TestStreamCheck(t *testing.T) {
	k := kit(t, notify.WithClock(time.Now))
	var revoked atomic.Bool
	base := serve(t, k, notify.StreamTiming(50*time.Millisecond, time.Minute),
		notify.StreamCheck(func(c *nitro.Ctx) func(context.Context) error {
			user := strings.Clone(c.Header("X-User"))
			return func(context.Context) error {
				if revoked.Load() && user == "ana" {
					return notify.ErrUnauthenticated
				}
				return nil
			}
		}))
	ana, _ := openStream(t, base, "t1", "ana")
	bia, _ := openStream(t, base, "t1", "bia")
	next(t, ana, "ping")
	revoked.Store(true)
	if ev := next(t, ana, "error"); !strings.Contains(ev.data, "UNAUTHENTICATED") {
		t.Fatalf("error event %+v", ev)
	}
	select {
	case _, ok := <-ana:
		for ok {
			_, ok = <-ana
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ana's stream stayed open")
	}
	next(t, bia, "ping") // others keep theirs
}
