package notify_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/notifytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

var chatTypes = notify.Define(fstest.MapFS{
	"deploy.done/chat.txt":    {Data: []byte("Deploy {{.Data.Text}} done")},
	"deploy.done/url.txt":     {Data: []byte("{{.Link \"/deploys\" .Data.Text}}")},
	"invoice.late/chat.txt":   {Data: []byte("Invoice late")},
	"invoice.late/inapp.txt":  {Data: []byte("Invoice late")},
	"order.created/inapp.txt": {Data: []byte("Order")},
},
	notify.Type("deploy.done", notify.Category("ops"), notify.Channels(notify.Chat), notify.Sample(comment{Text: "v1"})),
	notify.Type("invoice.late", notify.Category("billing"), notify.Channels(notify.Chat, notify.InApp)),
	notify.Type("order.created", notify.Category("orders"), notify.Channels(notify.InApp, notify.Webhook)),
)

type chatServer struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
	paths  []string
	status int
}

func newChatServer(t *testing.T) *chatServer {
	s := &chatServer{status: 200}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		s.mu.Lock()
		s.bodies = append(s.bodies, m)
		s.paths = append(s.paths, r.URL.Path)
		st := s.status
		s.mu.Unlock()
		w.WriteHeader(st)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *chatServer) got() ([]map[string]any, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.bodies...), append([]string(nil), s.paths...)
}

func TestChatTargetValidation(t *testing.T) {
	n, err := notify.New(notify.Config{Secret: notifytest.Secret}, notify.WithTypes(chatTypes), notify.WithHooks(notify.Hooks{OnWebhook: func(context.Context, *notify.Message) error { return nil }}))
	if err != nil {
		t.Fatal(err)
	}
	ok := map[string]string{
		notify.ChatSlack:   "https://hooks.slack.com/services/T000/B000/XXXX",
		notify.ChatDiscord: "https://discord.com/api/webhooks/123/abc",
		notify.ChatTeams:   "https://contoso.webhook.office.com/webhookb2/abc",
		notify.ChatGoogle:  "https://chat.googleapis.com/v1/spaces/AAA/messages?key=k&token=t",
	}
	for kind, u := range ok {
		v, err := n.CreateChatTarget(bg, "t1", notify.ChatTargetInput{Kind: kind, URL: u, Categories: []string{"ops"}})
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if strings.Contains(v.URL, "XXXX") || strings.Contains(v.URL, "abc") || strings.Contains(v.URL, "token=t") {
			t.Fatalf("URL not masked: %s", v.URL)
		}
	}
	raw, _ := n.Store().ChatTargets(bg, "t1")
	for _, t2 := range raw {
		if !strings.HasPrefix(t2.URL, "v1.") || strings.Contains(t2.URL, "hooks.slack.com") {
			t.Fatalf("URL not sealed at rest: %s", t2.URL)
		}
	}
	for _, bad := range []notify.ChatTargetInput{
		{Kind: notify.ChatSlack, URL: "https://evil.example.com/services/T/B/X"},
		{Kind: notify.ChatSlack, URL: "http://hooks.slack.com/services/T/B/X"},
		{Kind: notify.ChatSlack, URL: "https://hooks.slack.com:8443/services/T/B/X"},
		{Kind: notify.ChatSlack, URL: "https://hooks.slack.com.evil.com/services/T/B/X"},
		{Kind: notify.ChatDiscord, URL: "https://127.0.0.1/api/webhooks/1/x"},
		{Kind: notify.ChatDiscord, URL: "https://169.254.169.254/latest/meta-data"},
		{Kind: notify.ChatDiscord, URL: "https://[::1]/api/webhooks/1/x"},
		{Kind: notify.ChatSlack, URL: "https://hooks.slack.com@evil.example.com/services/T/B/X"},
		{Kind: notify.ChatSlack, URL: "https://user:pw@hooks.slack.com/services/T/B/X"},
		{Kind: notify.ChatSlack, URL: "file:///etc/passwd"},
		{Kind: notify.ChatTeams, URL: "https://webhook.office.com.evil.com/x"},
		{Kind: "irc", URL: "https://hooks.slack.com/services/T/B/X"},
		{Kind: notify.ChatSlack, URL: "https://hooks.slack.com/services/T/B/X", Categories: []string{"nope"}},
		{Kind: notify.ChatSlack, URL: "https://hooks.slack.com/services/T/B/X", Description: "a\nb"},
	} {
		if _, err := n.CreateChatTarget(bg, "t1", bad); !errors.Is(err, notify.ErrInvalidInput) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if list, _ := n.ChatTargets(bg, "t2"); len(list) != 0 {
		t.Fatal("targets leaked across tenants")
	}
}

func TestChatDelivery(t *testing.T) {
	var hooked []*notify.Message
	k := notifytest.New(t, chatTypes, notify.WithHooks(notify.Hooks{OnWebhook: func(_ context.Context, m *notify.Message) error {
		hooked = append(hooked, m)
		return nil
	}}))
	srv := newChatServer(t)
	for kind, cats := range map[string][]string{notify.ChatSlack: {"ops"}, notify.ChatDiscord: nil, notify.ChatTeams: {"billing"}} {
		if _, err := k.CreateChatTarget(bg, "t1", notify.ChatTargetInput{Kind: kind, URL: srv.URL + "/" + kind + "/secret-path", Categories: cats}); err != nil {
			t.Fatal(err)
		}
	}
	// Three recipients, one Send: the tenant's channels get one post each.
	if _, err := k.Send(bg, "deploy.done", notify.To("ana", "bia", "caio"), comment{Text: "v42"}, notify.Tenant("t1")); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	bodies, paths := srv.got()
	if len(bodies) != 2 {
		t.Fatalf("posts %d %v", len(bodies), paths)
	}
	for i, b := range bodies {
		switch {
		case strings.HasPrefix(paths[i], "/slack/"):
			if b["text"] != "Deploy v42 done\nhttps://app.example.com/deploys/v42" {
				t.Fatalf("slack %v", b)
			}
		case strings.HasPrefix(paths[i], "/discord/"):
			if b["content"] != "Deploy v42 done\nhttps://app.example.com/deploys/v42" || b["allowed_mentions"] == nil {
				t.Fatalf("discord %v", b)
			}
		default:
			t.Fatalf("posted to %s (not in category)", paths[i])
		}
	}
	// Teams follows billing.
	if _, err := k.Send(bg, "invoice.late", notify.To("ana"), nil, notify.Tenant("t1")); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	bodies, paths = srv.got()
	teams := 0
	for i, p := range paths {
		if strings.HasPrefix(p, "/teams/") {
			teams++
			card := bodies[i]["attachments"].([]any)[0].(map[string]any)["content"].(map[string]any)
			if card["type"] != "AdaptiveCard" {
				t.Fatalf("teams body %v", bodies[i])
			}
		}
	}
	if teams != 1 || len(paths) != 4 {
		t.Fatalf("teams posts %d of %v", teams, paths)
	}
	// A server error retries; the stored error never carries the URL.
	srv.mu.Lock()
	srv.status = 500
	srv.mu.Unlock()
	sent, err := k.Send(bg, "deploy.done", notify.To("ana"), comment{Text: "v43"}, notify.Tenant("t1"))
	if err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	ds, _ := k.Store().Deliveries(bg, sent[0].ID)
	if ds[0].Status != notify.DeliveryPending || ds[0].Attempts != 1 || strings.Contains(ds[0].Error, "secret-path") {
		t.Fatalf("retry %+v", ds[0])
	}
	// 404: the webhook was deleted on the service, a permanent failure.
	srv.mu.Lock()
	srv.status = 404
	srv.mu.Unlock()
	k.Clock.Advance(notify.DefaultSchedule[0] * 2)
	k.Flush(t)
	ds, _ = k.Store().Deliveries(bg, sent[0].ID)
	if ds[0].Status != notify.DeliveryFailed || strings.Contains(ds[0].Error, "secret-path") {
		t.Fatalf("permanent %+v", ds[0])
	}
	// The webhook channel goes to the hook.
	if _, err := k.Send(bg, "order.created", notify.To("ana"), map[string]int{"id": 7}, notify.Tenant("t1")); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	if len(hooked) != 1 || hooked[0].Notification.Type != "order.created" || string(hooked[0].Notification.Data) != `{"id":7}` {
		t.Fatalf("hook %+v", hooked)
	}
}

func TestAdminAPI(t *testing.T) {
	k := notifytest.New(t, chatTypes, notify.WithHooks(notify.Hooks{OnWebhook: func(context.Context, *notify.Message) error { return nil }}))
	srv := newChatServer(t)
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.Mount(app, "/notifications",
		notify.RecipientOf(func(c *nitro.Ctx) (string, string, error) { return c.Header("X-Tenant"), c.Header("X-User"), nil }),
		notify.TenantOf(func(c *nitro.Ctx) (string, error) { return c.Header("X-Tenant"), nil }),
		notify.AuthorizeWith(func(c *nitro.Ctx, perm string) error {
			if perm != notify.PermManage || c.Header("X-Admin") != "yes" {
				return notify.ErrForbidden
			}
			return nil
		}))
	base := notifytest.Serve(t, app)
	t.Cleanup(k.CloseStreams)
	admin := as(t, base, "t1", "boss")
	admin.Headers["X-Admin"] = "yes"
	other := as(t, base, "t2", "boss2")
	other.Headers["X-Admin"] = "yes"
	user := as(t, base, "t1", "ana")

	if r := user.Do("GET", "/notifications/chat-targets", nil); r.Status != 403 {
		t.Fatalf("non-admin %d", r.Status)
	}
	r := admin.Do("POST", "/notifications/chat-targets", map[string]any{"kind": "slack", "url": srv.URL + "/slack/secret-path"})
	if r.Status != 201 || strings.Contains(string(r.Raw), "secret-path") || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("create %d %s", r.Status, r.Raw)
	}
	id := r.Body["chat_target"].(map[string]any)["id"].(string)
	if r := admin.Do("GET", "/notifications/chat-targets", nil); strings.Contains(string(r.Raw), "secret-path") || !strings.Contains(string(r.Raw), id) {
		t.Fatalf("list %s", r.Raw)
	}
	if r := other.Do("GET", "/notifications/chat-targets", nil); strings.Contains(string(r.Raw), id) {
		t.Fatal("other tenant sees the target")
	}
	if r := other.Do("DELETE", "/notifications/chat-targets/"+id, nil); r.Status != 404 {
		t.Fatalf("foreign delete %d", r.Status)
	}
	if _, err := k.Send(bg, "deploy.done", notify.To("ana"), comment{Text: "v1"}, notify.Tenant("t1")); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	r = admin.Do("GET", "/notifications/deliveries?channel=chat&limit=10", nil)
	list, _ := r.Body["deliveries"].([]any)
	if r.Status != 200 || len(list) != 1 {
		t.Fatalf("deliveries %d %s", r.Status, r.Raw)
	}
	did := list[0].(map[string]any)["id"].(string)
	if r := other.Do("GET", "/notifications/deliveries", nil); strings.Contains(string(r.Raw), did) {
		t.Fatal("other tenant sees deliveries")
	}
	if r := other.Do("POST", "/notifications/deliveries/"+did+"/resend", nil); r.Status != 404 {
		t.Fatalf("foreign resend %d", r.Status)
	}
	if r := admin.Do("POST", "/notifications/deliveries/"+did+"/resend", nil); r.Status != 202 {
		t.Fatalf("resend %d %s", r.Status, r.Raw)
	}
	k.Flush(t)
	if bodies, _ := srv.got(); len(bodies) != 2 {
		t.Fatalf("resent posts %d", len(bodies))
	}
	if r := admin.Do("DELETE", "/notifications/chat-targets/"+id, nil); r.Status != 204 {
		t.Fatalf("delete %d", r.Status)
	}
	// Without TenantOf/AuthorizeWith the admin routes do not exist.
	plain := nitro.New(nitro.Config{DisableTelemetry: true})
	k.Mount(plain, "/n", notify.RecipientOf(func(*nitro.Ctx) (string, string, error) { return "t1", "ana", nil }))
	pbase := notifytest.Serve(t, plain)
	if r := notifytest.NewClient(t, pbase).Do("GET", "/n/chat-targets", nil); r.Status == 200 {
		t.Fatal("admin route mounted without guards")
	}
}
