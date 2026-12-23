package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/notifytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

const pw = "correct horse battery"

// TestSignupMessagesAndFeed: identity's verification e-mail is delivered by
// notify; a message notifies the recipient by e-mail and in the feed, live
// on the stream; preferences turn the e-mail off.
func TestSignupMessagesAndFeed(t *testing.T) {
	ctx := context.Background()
	var n *notify.Notify
	ik := identitytest.New(t, identity.Config{Development: true}, identity.WithMailer(AuthMailer(&n)))
	nk := notifytest.New(t, Types, notify.WithResolver(Accounts{ID: ik.ID}))
	n = nk.Notify
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	Routes(app, ik.ID, n)
	base := identitytest.Serve(t, app)
	t.Cleanup(n.CloseStreams) // before the server's shutdown, which waits for streams

	signup := func(name string) (*identitytest.Client, string) {
		t.Helper()
		c := identitytest.NewClient(t, base)
		email := strings.ToLower(name) + "@example.com"
		if r := c.Do("POST", "/auth/register", map[string]any{"email": email, "password": pw, "name": name}); r.Status >= 300 {
			t.Fatalf("register %s: %d %s", name, r.Status, r.Raw)
		}
		ik.ID.Flush() // identity mails in the background
		nk.Flush(t)
		var link string
		for _, e := range nk.Mailer.Emails() {
			if e.To == email {
				for _, f := range strings.Fields(e.Text) {
					if strings.Contains(f, "token=") {
						link = f
					}
				}
			}
		}
		_, token, ok := strings.Cut(link, "token=")
		if !ok {
			t.Fatalf("no verification e-mail for %s via notify: %+v", email, nk.Mailer.Emails())
		}
		if r := c.Do("POST", "/auth/verify-email", map[string]any{"token": token}); r.Status >= 300 {
			t.Fatalf("verify %s: %d %s", name, r.Status, r.Raw)
		}
		r := c.Do("POST", "/auth/login", map[string]any{"email": email, "password": pw, "mode": "token"})
		if r.Status != 200 {
			t.Fatalf("login %s: %d %s", name, r.Status, r.Raw)
		}
		c.Headers["Authorization"] = "Bearer " + r.Str("access_token")
		acc, err := ik.ID.AccountByEmail(ctx, email)
		if err != nil {
			t.Fatal(err)
		}
		return c, acc.ID
	}
	ana, _ := signup("Ana")
	bia, biaID := signup("Bia")

	// Bia listens on the stream.
	req, _ := http.NewRequest("GET", base+"/notifications/stream", nil)
	req.Header.Set("Authorization", bia.Headers["Authorization"])
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("stream: %d %s", resp.StatusCode, raw)
	}
	defer resp.Body.Close()
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()

	mails := len(nk.Mailer.Emails())
	if r := ana.Do("POST", "/messages", map[string]any{"to": biaID, "text": "<b>lunch?</b>"}); r.Status != 202 {
		t.Fatalf("message: %d %s", r.Status, r.Raw)
	}
	deadline := time.After(5 * time.Second)
	for got := false; !got; {
		select {
		case l := <-lines:
			got = strings.HasPrefix(l, "data:") && strings.Contains(l, "New message from Ana")
		case <-deadline:
			t.Fatal("no stream event")
		}
	}
	nk.Flush(t)
	all := nk.Mailer.Emails()
	if len(all) != mails+1 || all[mails].To != "bia@example.com" || !strings.Contains(all[mails].HTML, "&lt;b&gt;lunch?&lt;/b&gt;") {
		t.Fatalf("message e-mail: %+v", all[mails:])
	}
	if r := bia.Do("GET", "/notifications/unread-count", nil); r.Status != 200 || r.Body["count"] != float64(1) {
		t.Fatalf("unread: %d %s", r.Status, r.Raw)
	}

	// Bia turns message e-mails off: the feed still gets them.
	if r := bia.Do("PUT", "/notifications/preferences", map[string]any{"preferences": []map[string]any{
		{"category": "messages", "channel": "mail", "enabled": false}}}); r.Status >= 300 {
		t.Fatalf("preferences: %d %s", r.Status, r.Raw)
	}
	ana.Do("POST", "/messages", map[string]any{"to": biaID, "text": "again"})
	nk.Flush(t)
	if got := len(nk.Mailer.Emails()); got != mails+1 {
		t.Fatalf("e-mail after opting out: %d", got)
	}
	if r := bia.Do("GET", "/notifications/unread-count", nil); r.Body["count"] != float64(2) {
		t.Fatalf("unread after opt-out: %s", r.Raw)
	}
	// Ana cannot read Bia's feed: her own is empty.
	if r := ana.Do("GET", "/notifications/unread-count", nil); r.Body["count"] != float64(0) {
		t.Fatalf("ana unread: %s", r.Raw)
	}
	if r := ana.Do("POST", "/messages", map[string]any{"to": "nope", "text": "x"}); r.Status != 404 {
		t.Fatalf("unknown recipient: %d", r.Status)
	}
}
