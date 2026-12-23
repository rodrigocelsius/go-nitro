package notify_test

import (
	"strings"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf8"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/notifytest"
)

const xss = `<script>alert(1)</script>"><img src=x onerror=alert(2)>`

// TestSecurityEscaping: data from users never becomes markup in e-mails,
// headers or the unsubscribe pages, and the feed is JSON only.
func TestSecurityEscaping(t *testing.T) {
	k := kit(t)
	base := serve(t, k)
	inv := sampleInvoice
	inv.Note, inv.Number = xss, `x"/><svg onload=1>`
	if _, err := k.Send(bg, "invoice.paid", []notify.Recipient{{ID: "ana", Email: "ana@example.com", Name: "Ana"}}, inv); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	e := k.Mailer.Emails()[0]
	if strings.Contains(e.HTML, "<script") || strings.Contains(e.HTML, "<img") || strings.Contains(e.HTML, `"/><svg`) {
		t.Fatalf("markup in mail.html: %s", e.HTML)
	}
	if strings.ContainsAny(e.Subject, "\r\n") {
		t.Fatalf("subject %q", e.Subject)
	}
	r := as(t, base, "", "ana").Do("GET", "/notifications/", nil)
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") || r.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("feed served as %q", ct)
	}
	// Header injection through the recipient is refused, not sanitized.
	for _, rc := range []notify.Recipient{
		{ID: "x", Email: "a@example.com", Name: "Ana\r\nBcc: victim@example.com"},
		{ID: "x", Email: "a@example.com\r\nBcc: victim@example.com"},
		{ID: "x\nadmin", Email: "a@example.com"},
	} {
		if _, err := k.Send(bg, "invoice.paid", []notify.Recipient{rc}, sampleInvoice); err == nil {
			t.Errorf("recipient %+v accepted", rc)
		}
	}
	// The unsubscribe pages reflect nothing unescaped.
	c := notifytest.NewClient(t, base)
	r = c.Do("GET", "/notifications/unsubscribe?token="+strings.ReplaceAll(xss, " ", "%20"), nil)
	if r.Status != 400 || strings.Contains(string(r.Raw), "<script") || !strings.Contains(r.Header.Get("Content-Security-Policy"), "default-src") {
		t.Fatalf("unsubscribe page %d %s", r.Status, r.Raw)
	}
	tok := k.UnsubscribeToken("", "ana", "billing")
	r = c.Do("GET", "/notifications/unsubscribe?token="+tok, nil)
	if r.Status != 200 || strings.Contains(string(r.Raw), "<script") {
		t.Fatalf("unsubscribe form %d %s", r.Status, r.Raw)
	}
}

// TestSecurityForgedUnsubscribe: only a token signed with the secret, for
// that recipient and category, turns e-mail off; required types stay on.
func TestSecurityForgedUnsubscribe(t *testing.T) {
	k := kit(t)
	base := serve(t, k)
	good := k.UnsubscribeToken("t1", "ana", "billing")
	payload, sig, _ := strings.Cut(good, ".")
	forged := []string{
		"",
		payload,
		payload + ".",
		payload + "." + strings.Repeat("A", len(sig)),
		strings.Replace(good, payload, k.UnsubscribeToken("t1", "bia", "billing")[:len(payload)], 1),
		// Same fields, another secret.
		mustOtherSecret(t).UnsubscribeToken("t1", "ana", "billing"),
		strings.Repeat("a", 3000) + "." + sig,
	}
	c := notifytest.NewClient(t, base)
	for _, tok := range forged {
		if r := c.Do("POST", "/notifications/unsubscribe?token="+tok, nil); r.Status != 400 {
			t.Errorf("forged token %q: %d", tok, r.Status)
		}
	}
	prefs, err := k.Preferences(bg, "t1", "ana")
	if err != nil {
		t.Fatal(err)
	}
	for _, cs := range prefs {
		for _, ch := range cs.Channels {
			if !ch.Enabled {
				t.Fatalf("a forged token changed %s/%s", cs.Category, ch.Channel)
			}
		}
	}
	// A real token for a required category changes nothing.
	c.Do("POST", "/notifications/unsubscribe?token="+k.UnsubscribeToken("t1", "ana", "security"), nil)
	if _, err := k.Send(bg, "security.alert", []notify.Recipient{{ID: "ana", TenantID: "t1", Email: "ana@example.com"}}, alert{What: "login"}); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	if len(k.Mailer.Emails()) != 1 {
		t.Fatal("required type silenced by unsubscribe")
	}
}

func mustOtherSecret(t *testing.T) *notify.Notify {
	t.Helper()
	n, err := notify.New(notify.Config{Secret: strings.Repeat("z", 32)}, notify.WithTypes(catalog()), notify.WithMail(&notifytest.Mailer{}))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestSecuritySendLimits: oversized batches and payloads are refused.
func TestSecuritySendLimits(t *testing.T) {
	k := kit(t)
	big := make([]string, 1001)
	for i := range big {
		big[i] = "u"
	}
	if _, err := k.Send(bg, "invoice.paid", notify.To(big...), sampleInvoice); err == nil {
		t.Fatal("1001 recipients accepted")
	}
	inv := sampleInvoice
	inv.Note = strings.Repeat("x", 70<<10)
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), inv); err == nil {
		t.Fatal("70 KiB of data accepted")
	}
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice, notify.Key(strings.Repeat("k", 201))); err == nil {
		t.Fatal("long key accepted")
	}
}

// FuzzTemplateData renders arbitrary user data: no panic, one-line
// subjects, no markup in the HTML part, valid UTF-8 everywhere.
func FuzzTemplateData(f *testing.F) {
	for _, s := range []string{"ok", xss, "a\r\nBcc: x@y.z", "\x00\xff", "{{.Data}}", "日本語 ✓", strings.Repeat("é", 300)} {
		f.Add(s, s)
	}
	f.Fuzz(func(t *testing.T, note, number string) {
		k := notifytest.New(t, catalog())
		inv := sampleInvoice
		inv.Note, inv.Number = note, number
		if _, err := k.Send(bg, "invoice.paid", []notify.Recipient{{ID: "ana", Email: "ana@example.com"}}, inv); err != nil {
			return // refused input is fine
		}
		k.Flush(t)
		for _, e := range k.Mailer.Emails() {
			if strings.ContainsAny(e.Subject, "\r\n") || !utf8.ValidString(e.Subject) {
				t.Fatalf("subject %q", e.Subject)
			}
			if strings.Contains(e.HTML, "<script") || strings.Contains(e.HTML, "<img") {
				t.Fatalf("markup in HTML for %q", note)
			}
		}
		page, err := k.Feed(bg, "", "ana", false, "", 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			if !utf8.ValidString(it.Title) || !utf8.ValidString(it.Body) {
				t.Fatalf("invalid UTF-8 in the feed: %q", it.Title)
			}
		}
	})
}

// FuzzUnsubscribeToken: parsing never panics and only canonical tokens
// signed with the secret are accepted.
func FuzzUnsubscribeToken(f *testing.F) {
	n := mustSecret(f)
	f.Add(n.UnsubscribeToken("t1", "ana", "billing"))
	f.Add("")
	f.Add(".")
	f.Add("MQBhbmEAYmlsbGluZw.AAAA")
	f.Fuzz(func(t *testing.T, tok string) {
		tenant, rcpt, cat, err := n.ParseUnsubscribeToken(tok)
		if err != nil {
			return
		}
		if n.UnsubscribeToken(tenant, rcpt, cat) != tok {
			t.Fatalf("accepted a non-canonical token %q", tok)
		}
	})
}

func mustSecret(f *testing.F) *notify.Notify {
	n, err := notify.New(notify.Config{Secret: notifytest.Secret}, notify.WithTypes(catalog()), notify.WithMail(&notifytest.Mailer{}),
		notify.WithClock(func() time.Time { return time.Unix(0, 0) }))
	if err != nil {
		f.Fatal(err)
	}
	return n
}

// TestSecuritySensitiveData (T-16): a Sensitive type's data is sealed
// at rest and opened only to render; a Sensitive type cannot reach the feed.
func TestSecuritySensitiveData(t *testing.T) {
	fs := fstest.MapFS{
		"templates/auth.message/mail.subject.txt": {Data: []byte("{{.Data.Subject}}")},
		"templates/auth.message/mail.txt":         {Data: []byte("{{.Data.Text}}")},
		"templates/auth.message/inapp.txt":        {Data: []byte("{{.Data.Subject}}")},
	}
	type msg struct{ Subject, Text string }
	types := notify.Define(fs, notify.Type("auth.message", notify.Channels(notify.Mail), notify.Required(), notify.Sensitive(),
		notify.Sample(msg{Subject: "s", Text: "t"})))
	k := notifytest.New(t, types)
	const secret = "https://app.example.com/reset?token=s3cr3t-reset-token"
	nts, err := k.Send(bg, "auth.message", []notify.Recipient{{Email: "ana@example.com"}}, msg{Subject: "Reset", Text: secret})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(nts[0].Data), "s3cr3t") {
		t.Fatalf("Send returns the data as given: %s", nts[0].Data)
	}
	stored, err := k.Store().NotificationByID(bg, nts[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored.Data), "s3cr3t") || !strings.HasPrefix(string(stored.Data), `"v1.`) {
		t.Fatalf("stored in clear: %s", stored.Data)
	}
	k.Flush(t)
	if e := k.Mailer.Emails(); len(e) != 1 || !strings.Contains(e[0].Text, secret) {
		t.Fatalf("delivered %+v", e)
	}
	// Copied to another row, the sealed data does not open.
	other, _ := k.Send(bg, "auth.message", []notify.Recipient{{Email: "bia@example.com"}}, msg{Subject: "Hi", Text: "x"})
	o, _ := k.Store().NotificationByID(bg, other[0].ID)
	if string(o.Data) == string(stored.Data) {
		t.Fatal("same ciphertext for different rows")
	}

	bad := notify.Define(fs, notify.Type("auth.message", notify.Channels(notify.Mail, notify.InApp), notify.Sensitive(),
		notify.Sample(msg{Subject: "s", Text: "t"})))
	if _, err := notify.New(notify.Config{Secret: notifytest.Secret, Development: true}, notify.WithTypes(bad)); err == nil {
		t.Fatal("a Sensitive type with InApp was accepted")
	}
}

// TestSecurityMoneyRange (gosec G115): an amount outside int64 is a
// render error, never a wrapped (negative) value.
func TestSecurityMoneyRange(t *testing.T) {
	type amount struct{ N uint64 }
	fs := fstest.MapFS{
		"templates/x.money/mail.subject.txt": {Data: []byte("Paid")},
		"templates/x.money/mail.txt":         {Data: []byte(`{{money .Data.N "BRL"}}`)},
	}
	k := notifytest.New(t, notify.Define(fs, notify.Type("x.money", notify.Channels(notify.Mail), notify.Sample(amount{N: 100}))))
	for _, n := range []uint64{1 << 63, ^uint64(0)} {
		if _, err := k.Send(bg, "x.money", []notify.Recipient{{Email: "ana@example.com"}}, amount{N: n}); err != nil {
			t.Fatal(err)
		}
	}
	k.Flush(t)
	if e := k.Mailer.Emails(); len(e) != 0 {
		t.Fatalf("rendered %q", e[0].Text)
	}
}
