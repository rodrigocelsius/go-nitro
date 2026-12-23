package notify_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	notifymail "github.com/rodrigocelsius/go-nitro/modules/notify/v3/mail"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/notifytest"
)

var bg = context.Background()

type invoice struct {
	Number string    `json:"number"`
	Amount int64     `json:"amount"`
	Due    time.Time `json:"due"`
	Note   string    `json:"note"`
}

var sampleInvoice = invoice{Number: "42", Amount: 4200, Due: time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC), Note: "ok"}

var templates = fstest.MapFS{
	"templates/invoice.paid/mail.subject.txt":    {Data: []byte("Invoice {{.Data.Number}} paid: {{.Data.Note}}")},
	"templates/invoice.paid/mail.txt":            {Data: []byte("Hi {{.Recipient.Name}}, {{money .Data.Amount \"brl\"}} on {{date .Data.Due}}. {{.Link \"/invoices\" .Data.Number}} {{url \"a b/c\"}}")},
	"templates/invoice.paid/mail.html":           {Data: []byte(`<p>{{.Data.Note}}</p><a href="{{.Link "/invoices" .Data.Number}}">open</a>`)},
	"templates/invoice.paid/inapp.txt":           {Data: []byte("Invoice {{.Data.Number}} paid\n{{money .Data.Amount \"BRL\"}}")},
	"templates/invoice.paid/url.txt":             {Data: []byte("{{.Link \"/invoices\" .Data.Number}}")},
	"templates/invoice.paid/pt/mail.subject.txt": {Data: []byte("Fatura {{.Data.Number}} paga")},
	"templates/invoice.paid/pt-BR/inapp.txt":     {Data: []byte("Fatura {{.Data.Number}} paga\n{{money .Data.Amount \"BRL\"}} em {{date .Data.Due}}")},
	"templates/security.alert/mail.subject.txt":  {Data: []byte("Security alert")},
	"templates/security.alert/mail.txt":          {Data: []byte("{{.Data.What}}")},
	"templates/comment.added/mail.subject.txt":   {Data: []byte("{{len .Items}} new comments")},
	"templates/comment.added/mail.txt":           {Data: []byte("{{range .Items}}- {{.Text}}\n{{end}}")},
	"templates/comment.added/inapp.txt":          {Data: []byte("New comment\n{{.Data.Text}}")},
}

type alert struct {
	What string `json:"what"`
}

type comment struct {
	Text string `json:"text"`
}

func catalog() notify.Types {
	return notify.Define(templates,
		notify.Type("invoice.paid", notify.Category("billing"), notify.Channels(notify.Mail, notify.InApp), notify.Sample(sampleInvoice)),
		notify.Type("security.alert", notify.Channels(notify.Mail), notify.Required(), notify.Sample(alert{What: "new login"})),
		notify.Type("comment.added", notify.Category("social"), notify.Channels(notify.Mail, notify.InApp), notify.Digest(10*time.Minute), notify.Sample(comment{Text: "hi"})),
	)
}

func kit(t *testing.T, opts ...notify.Option) *notifytest.Kit {
	t.Helper()
	return notifytest.New(t, catalog(), append([]notify.Option{notify.WithResolver(notify.ResolverFunc(
		func(_ context.Context, tenant, id string) (notify.Recipient, error) {
			if id == "ghost" {
				return notify.Recipient{}, notify.ErrNotFound
			}
			return notify.Recipient{ID: id, TenantID: tenant, Email: id + "@example.com", Name: "Ana"}, nil
		}))}, opts...)...)
}

func TestInvalidCatalogFailsAtBoot(t *testing.T) {
	cases := map[string]notify.Types{
		"missing template": notify.Define(fstest.MapFS{"x.y/mail.txt": {Data: []byte("x")}},
			notify.Type("x.y", notify.Channels(notify.Mail))),
		"broken template": notify.Define(fstest.MapFS{"x.y/inapp.txt": {Data: []byte("{{.Data")}},
			notify.Type("x.y", notify.Channels(notify.InApp))),
		"field not in sample": notify.Define(fstest.MapFS{"x.y/inapp.txt": {Data: []byte("{{.Data.Nope}}")}},
			notify.Type("x.y", notify.Channels(notify.InApp), notify.Sample(comment{}))),
		"unknown file": notify.Define(fstest.MapFS{"x.y/inapp.txt": {Data: []byte("x")}, "x.y/inap.txt": {Data: []byte("x")}},
			notify.Type("x.y", notify.Channels(notify.InApp))),
		"bad locale dir": notify.Define(fstest.MapFS{"x.y/inapp.txt": {Data: []byte("x")}, "x.y/../x/inapp.txt": {Data: []byte("x")}, "x.y/Portuguese/inapp.txt": {Data: []byte("x")}},
			notify.Type("x.y", notify.Channels(notify.InApp))),
		"bad name":       notify.Define(nil, notify.Type("Invoice", notify.Channels(notify.Log))),
		"no channels":    notify.Define(nil, notify.Type("x.y")),
		"declared twice": notify.Define(nil, notify.Type("x.y", notify.Channels(notify.Log)), notify.Type("x.y", notify.Channels(notify.Log))),
		"missing locale field": notify.Define(fstest.MapFS{"x.y/inapp.txt": {Data: []byte("{{.Data.Text}}")}, "x.y/pt/inapp.txt": {Data: []byte("{{.Data.Texto}}")}},
			notify.Type("x.y", notify.Channels(notify.InApp), notify.Sample(comment{}))),
	}
	for name, types := range cases {
		if _, err := notify.New(notify.Config{Secret: notifytest.Secret}, notify.WithTypes(types)); err == nil {
			t.Errorf("%s: New accepted the catalog", name)
		}
	}
	// A channel nobody configured.
	sms := notify.Define(fstest.MapFS{"x.y/sms.txt": {Data: []byte("x")}}, notify.Type("x.y", notify.Channels(notify.SMS)))
	if _, err := notify.New(notify.Config{Secret: notifytest.Secret}, notify.WithTypes(sms)); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("SMS without a channel: %v", err)
	}
	if _, err := notify.New(notify.Config{Secret: notifytest.Secret}, notify.WithTypes(sms), notify.WithChannel(notifytest.NewChannel(notify.SMS))); err != nil {
		t.Fatal(err)
	}
	if _, err := notify.New(notify.Config{Secret: "short"}, notify.WithTypes(catalog())); err == nil {
		t.Fatal("short secret accepted")
	}
	if cats := catalog().Categories(); len(cats) != 3 || cats[0].Name != "billing" || !cats[1].Required {
		t.Fatalf("categories %+v", cats)
	}
}

func TestSendRendersMailAndFeed(t *testing.T) {
	k := kit(t)
	inv := sampleInvoice
	inv.Note = `<script>alert(1)</script>`
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), inv, notify.Tenant("t1")); err != nil {
		t.Fatal(err)
	}
	// In-app is in the feed already, in the Send's transaction.
	items, _ := k.Store().FeedItems(bg, notify.FeedQuery{TenantID: "t1", RecipientID: "ana"})
	if len(items) != 1 || items[0].Title != "Invoice 42 paid" || items[0].Body != "BRL 42.00" || items[0].URL != "https://app.example.com/invoices/42" {
		t.Fatalf("feed %+v", items)
	}
	if len(k.Mailer.Emails()) != 0 {
		t.Fatal("mail sent before the dispatcher ran")
	}
	if n := k.Flush(t); n != 1 {
		t.Fatalf("flushed %d", n)
	}
	es := k.Mailer.Emails()
	if len(es) != 1 {
		t.Fatalf("emails %d", len(es))
	}
	e := es[0]
	if e.To != "ana@example.com" || e.ToName != "Ana" || e.Subject != "Invoice 42 paid: <script>alert(1)</script>" {
		t.Fatalf("email %+v", e)
	}
	if strings.Contains(e.HTML, "<script>") || !strings.Contains(e.HTML, "&lt;script&gt;") {
		t.Fatalf("HTML not escaped: %s", e.HTML)
	}
	if !strings.Contains(e.Text, "BRL 42.00 on 2026-03-05") || !strings.HasSuffix(e.Text, " a%20b%2Fc") || !strings.HasPrefix(e.Unsubscribe, "https://app.example.com"+notify.UnsubscribePath+"?token=") {
		t.Fatalf("text %q unsubscribe %q", e.Text, e.Unsubscribe)
	}
	if k.Events.Count(notify.EventSent) != 2 { // in-app at Send, mail at Flush
		t.Fatalf("events %+v", k.Events.All())
	}
}

func TestMailFromPicksTheTenantsSender(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	flaky := 0
	k := kit(t, notify.WithMailFrom(func(_ context.Context, m *notify.Message) (string, *notifymail.DKIM, error) {
		switch m.Notification.TenantID {
		case "acme":
			return "Acme <alerts@acme.example>", &notifymail.DKIM{Domain: "acme.example", Selector: "berth", Key: key}, nil
		case "flaky":
			if flaky++; flaky == 1 {
				return "", nil, errors.New("identity is down")
			}
		}
		return "", nil, nil
	}))
	for _, tenant := range []string{"acme", "plain"} {
		if _, err := k.Send(bg, "security.alert", notify.To("ana"), alert{What: "x"}, notify.Tenant(tenant)); err != nil {
			t.Fatal(err)
		}
	}
	k.Flush(t)
	es := k.Mailer.Emails()
	if len(es) != 2 {
		t.Fatalf("emails %d", len(es))
	}
	byFrom := map[string]notifymail.Email{}
	for _, e := range es {
		byFrom[e.From] = e
	}
	if e := byFrom["Acme <alerts@acme.example>"]; e.DKIM == nil || e.DKIM.Domain != "acme.example" {
		t.Fatalf("acme %+v", es)
	}
	if e, ok := byFrom[""]; !ok || e.DKIM != nil {
		t.Fatalf("plain %+v", es)
	}
	// a failed lookup is retried like a failed delivery
	if _, err := k.Send(bg, "security.alert", notify.To("bia"), alert{What: "x"}, notify.Tenant("flaky")); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	if len(k.Mailer.Emails()) != 2 {
		t.Fatal("sent although the sender lookup failed")
	}
	k.Clock.Advance(time.Minute)
	k.Flush(t)
	if len(k.Mailer.Emails()) != 3 {
		t.Fatalf("not retried: %d", len(k.Mailer.Emails()))
	}
}

func TestSubjectIsOneLine(t *testing.T) {
	k := kit(t)
	inv := sampleInvoice
	inv.Note = "x\r\nBcc: evil@example.com"
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), inv, notify.Via(notify.Mail)); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	e := k.Mailer.Emails()[0]
	if strings.ContainsAny(e.Subject, "\r\n") || e.Subject != "Invoice 42 paid: x Bcc: evil@example.com" {
		t.Fatalf("subject %q", e.Subject)
	}
	// Contact data with CR/LF is refused at Send.
	if _, err := k.Send(bg, "invoice.paid", []notify.Recipient{{Email: "a@example.com\r\nBcc: x@example.com"}}, inv); !errors.Is(err, notify.ErrInvalidInput) {
		t.Fatalf("CRLF e-mail: %v", err)
	}
	if _, err := k.Send(bg, "invoice.paid", []notify.Recipient{{ID: "ana", Name: "Ana\nBcc: x"}}, inv); !errors.Is(err, notify.ErrInvalidInput) {
		t.Fatalf("CRLF name: %v", err)
	}
}

func TestLocaleFallback(t *testing.T) {
	k := kit(t)
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice, notify.Locale("pt-BR")); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	items, _ := k.Store().FeedItems(bg, notify.FeedQuery{RecipientID: "ana"})
	// inapp.txt from pt-BR/, with the pt formats.
	if items[0].Title != "Fatura 42 paga" || items[0].Body != "BRL 42,00 em 05/03/2026" {
		t.Fatalf("pt-BR feed %+v", items[0])
	}
	e := k.Mailer.Emails()[0]
	// mail.subject.txt from pt/, mail.txt from the root with pt formats.
	if e.Subject != "Fatura 42 paga" || !strings.Contains(e.Text, "BRL 42,00 on 05/03/2026") {
		t.Fatalf("pt-BR mail %+v", e)
	}
}

func TestRequiredTypesIgnoreOptOut(t *testing.T) {
	k := kit(t)
	_ = k.Store().SetPreferences(bg, "", "ana", []notify.Preference{
		{Category: "billing", Channel: notify.Mail, Enabled: false},
		{Category: "billing", Channel: notify.InApp, Enabled: false},
		{Category: "security", Channel: notify.Mail, Enabled: false},
	})
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Send(bg, "security.alert", notify.To("ana"), alert{What: "new login"}); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	es := k.Mailer.Emails()
	if len(es) != 1 || es[0].Subject != "Security alert" || es[0].Unsubscribe != "" {
		t.Fatalf("emails %+v", es)
	}
	if n, _ := k.Store().UnreadCount(bg, "", "ana"); n != 0 {
		t.Fatalf("in-app opt-out ignored: %d", n)
	}
	if k.Events.Count(notify.EventSkipped) != 2 {
		t.Fatalf("events %+v", k.Events.All())
	}
}

func TestIdempotencyKey(t *testing.T) {
	k := kit(t)
	a, err := k.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice, notify.Key("inv-42"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := k.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice, notify.Key("inv-42"))
	if err != nil || b[0].ID != a[0].ID {
		t.Fatalf("second send %v %v", b, err)
	}
	// Concurrent Sends with one key make one notification.
	var wg sync.WaitGroup
	ids := make(chan string, 20)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := k.Send(bg, "invoice.paid", notify.To("bia"), sampleInvoice, notify.Key("inv-43"))
			if err != nil {
				t.Error(err)
				return
			}
			ids <- got[0].ID
		}()
	}
	wg.Wait()
	close(ids)
	first := ""
	for id := range ids {
		if first == "" {
			first = id
		} else if id != first {
			t.Fatal("two notifications for one key")
		}
	}
	k.Flush(t)
	if len(k.Mailer.Emails()) != 2 {
		t.Fatalf("emails %d", len(k.Mailer.Emails()))
	}
}

func TestOutboxRollback(t *testing.T) {
	k := kit(t)
	boom := errors.New("boom")
	err := k.Store().InTx(bg, func(ctx context.Context) error {
		if _, err := k.Send(ctx, "invoice.paid", notify.To("ana"), sampleInvoice); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if k.Flush(t) != 0 || len(k.Mailer.Emails()) != 0 {
		t.Fatal("rolled-back notification delivered")
	}
	if n, _ := k.Store().UnreadCount(bg, "", "ana"); n != 0 {
		t.Fatal("rolled-back feed item kept")
	}
	// The app's own transaction (domain.BeginTxScope) works the same way.
	ctx, scope, _ := domain.BeginTxScope(bg)
	if _, err := k.Send(ctx, "invoice.paid", notify.To("ana"), sampleInvoice); err != nil {
		t.Fatal(err)
	}
	scope.Rollback(bg)
	if k.Flush(t) != 0 {
		t.Fatal("delivered after the app's rollback")
	}
}

func TestRetryPermanentAndExhausted(t *testing.T) {
	ch := notifytest.NewChannel("chat")
	types := notify.Define(fstest.MapFS{"x.y/chat.txt": {Data: []byte("hello")}}, notify.Type("x.y", notify.Channels(notify.Chat)))
	k := notifytest.New(t, types, notify.WithChannel(ch))
	calls := 0
	ch.SetFail(func(m *notify.Message) error {
		calls++
		if calls <= 2 {
			return errors.New("503")
		}
		return nil
	})
	if _, err := k.Send(bg, "x.y", notify.To("ana"), nil); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	if len(ch.Messages()) != 0 {
		t.Fatal("delivered on a failing attempt")
	}
	k.Clock.Advance(30 * time.Second)
	k.Flush(t)
	k.Clock.Advance(2 * time.Minute)
	k.Flush(t)
	if len(ch.Messages()) != 1 || calls != 3 {
		t.Fatalf("messages %d calls %d", len(ch.Messages()), calls)
	}
	// A permanent error stops at once.
	ch.SetFail(func(*notify.Message) error { return notify.Permanent(errors.New("410 gone")) })
	if _, err := k.Send(bg, "x.y", notify.To("bia"), nil); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	ds, _ := k.Store().ListDeliveries(bg, notify.DeliveryQuery{RecipientID: "bia"})
	if ds[0].Status != notify.DeliveryFailed || ds[0].Attempts != 1 || ds[0].Error != "410 gone" {
		t.Fatalf("permanent %+v", ds[0])
	}
	// The schedule spent: failed after 1 + 5 attempts.
	ch.SetFail(func(*notify.Message) error { return errors.New("timeout") })
	if _, err := k.Send(bg, "x.y", notify.To("caio"), nil); err != nil {
		t.Fatal(err)
	}
	for range 7 {
		k.Flush(t)
		k.Clock.Advance(7 * time.Hour)
	}
	ds, _ = k.Store().ListDeliveries(bg, notify.DeliveryQuery{RecipientID: "caio"})
	if ds[0].Status != notify.DeliveryFailed || ds[0].Attempts != 6 {
		t.Fatalf("exhausted %+v", ds[0])
	}
	if k.Events.Count(notify.EventFailed) != 2 {
		t.Fatalf("events %+v", k.Events.All())
	}
}

func TestResolverAndSendAt(t *testing.T) {
	k := kit(t)
	if _, err := k.Send(bg, "invoice.paid", notify.To("ghost"), sampleInvoice, notify.Via(notify.Mail)); err != nil {
		t.Fatal(err)
	}
	at := k.Clock.Now().Add(time.Hour)
	if _, err := k.Send(bg, "invoice.paid", notify.To("ana"), sampleInvoice, notify.SendAt(at)); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	if len(k.Mailer.Emails()) != 0 {
		t.Fatal("ghost or a delayed notification was mailed")
	}
	if n, _ := k.Store().UnreadCount(bg, "", "ana"); n != 0 {
		t.Fatal("delayed in-app shown early")
	}
	k.Clock.Advance(time.Hour)
	k.Flush(t)
	if len(k.Mailer.Emails()) != 1 {
		t.Fatal("delayed mail not sent")
	}
	if n, _ := k.Store().UnreadCount(bg, "", "ana"); n != 1 {
		t.Fatal("delayed in-app not shown")
	}
	// A contact without an account: mail only, no feed.
	if _, err := k.Send(bg, "invoice.paid", []notify.Recipient{{Email: "lead@example.com", Name: "Lead"}}, sampleInvoice); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	if es := k.Mailer.Emails(); es[len(es)-1].To != "lead@example.com" || es[len(es)-1].Unsubscribe != "" {
		t.Fatalf("contact mail %+v", es[len(es)-1])
	}
}

func TestDigestAndRateLimit(t *testing.T) {
	k := kit(t)
	for i := range 3 {
		if _, err := k.Send(bg, "comment.added", notify.To("ana"), comment{Text: fmt.Sprint("c", i)}); err != nil {
			t.Fatal(err)
		}
		k.Clock.Advance(time.Minute)
	}
	k.Flush(t)
	if len(k.Mailer.Emails()) != 0 {
		t.Fatal("digest sent before its window")
	}
	if n, _ := k.Store().UnreadCount(bg, "", "ana"); n != 3 {
		t.Fatalf("in-app is not digested: %d", n)
	}
	k.Clock.Advance(10 * time.Minute)
	k.Flush(t)
	es := k.Mailer.Emails()
	if len(es) != 1 || es[0].Subject != "3 new comments" || es[0].Text != "- c0\n- c1\n- c2\n" {
		t.Fatalf("digest %+v", es)
	}
	// Rate limit: 20 e-mails an hour per recipient by default.
	for i := range 25 {
		if _, err := k.Send(bg, "invoice.paid", notify.To("bia"), sampleInvoice, notify.Via(notify.Mail), notify.Key(fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	k.Flush(t)
	sent := 0
	for _, e := range k.Mailer.Emails() {
		if e.To == "bia@example.com" {
			sent++
		}
	}
	if sent != 20 {
		t.Fatalf("rate limit: %d sent", sent)
	}
}

func TestSendValidation(t *testing.T) {
	k := kit(t)
	for name, err := range map[string]error{
		"unknown type": func() error { _, err := k.Send(bg, "nope.x", notify.To("a"), nil); return err }(),
		"no recipient": func() error { _, err := k.Send(bg, "invoice.paid", nil, sampleInvoice); return err }(),
		"empty recipient": func() error {
			_, err := k.Send(bg, "invoice.paid", []notify.Recipient{{}}, sampleInvoice)
			return err
		}(),
		"bad data": func() error {
			_, err := k.Send(bg, "invoice.paid", notify.To("a"), map[string]any{"amount": "x"})
			return err
		}(),
		"bad locale": func() error {
			_, err := k.Send(bg, "invoice.paid", notify.To("a"), sampleInvoice, notify.Locale("../x"))
			return err
		}(),
		"bad via": func() error {
			_, err := k.Send(bg, "invoice.paid", notify.To("a"), sampleInvoice, notify.Via(notify.SMS))
			return err
		}(),
		"big data": func() error {
			_, err := k.Send(bg, "invoice.paid", notify.To("a"), strings.Repeat("x", 70<<10))
			return err
		}(),
	} {
		var ne *notify.Error
		if !errors.As(err, &ne) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnsubscribeToken(t *testing.T) {
	k := kit(t)
	tok := k.UnsubscribeToken("t1", "ana", "billing")
	tenant, rcpt, cat, err := k.ParseUnsubscribeToken(tok)
	if err != nil || tenant != "t1" || rcpt != "ana" || cat != "billing" {
		t.Fatal(tenant, rcpt, cat, err)
	}
	for _, bad := range []string{"", "x", tok + "x", strings.Replace(tok, ".", ".A", 1), "eA." + strings.SplitN(tok, ".", 2)[1]} {
		if _, _, _, err := k.ParseUnsubscribeToken(bad); !errors.Is(err, notify.ErrTokenInvalid) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDispatchersDoNotDuplicate(t *testing.T) {
	store := notify.NewMemoryStore()
	ch := notifytest.NewChannel(notify.Chat)
	types := notify.Define(fstest.MapFS{"x.y/chat.txt": {Data: []byte("hi")}}, notify.Type("x.y", notify.Channels(notify.Chat)))
	cfg := notify.Config{Secret: notifytest.Secret, Workers: 4, PollInterval: 5 * time.Millisecond, RateLimit: 1000}
	ctx, cancel := context.WithCancel(bg)
	var wg sync.WaitGroup
	var first *notify.Notify
	for i := range 3 {
		n, err := notify.New(cfg, notify.WithTypes(types), notify.WithStore(store), notify.WithChannel(ch))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = n
		}
		wg.Add(1)
		go func() { defer wg.Done(); _ = n.Start(ctx) }()
	}
	const total = 300
	for i := range total {
		if _, err := first.Send(bg, "x.y", notify.To(fmt.Sprint("r", i%7)), nil); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for len(ch.Messages()) < total && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	wg.Wait()
	seen := map[string]bool{}
	for _, m := range ch.Messages() {
		if seen[m.ID] {
			t.Fatalf("delivery %s twice", m.ID)
		}
		seen[m.ID] = true
	}
	if len(seen) != total {
		t.Fatalf("delivered %d of %d", len(seen), total)
	}
}

func TestConfigMailSender(t *testing.T) {
	if s, err := (notify.Config{}).MailSender(); err != nil {
		t.Fatal(err)
	} else if _, ok := s.(notifymail.LogSender); !ok {
		t.Fatalf("no MailURL: %T", s)
	}
	s, err := notify.Config{MailURL: "smtp://u:p@smtp.example.com:587", MailFrom: "no-reply@example.com"}.MailSender()
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := s.(*notifymail.SMTP); !ok || m.Host != "smtp.example.com" || m.From != "no-reply@example.com" {
		t.Fatalf("%T %+v", s, s)
	}
	if _, err := (notify.Config{MailURL: "ftp://x"}).MailSender(); err == nil {
		t.Fatal("bad URL accepted")
	}
}
