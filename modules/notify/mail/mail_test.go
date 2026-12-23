package mail_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/mail"
	"strconv"
	"strings"
	"testing"
	"time"

	notifymail "github.com/rodrigocelsius/go-nitro/modules/notify/v3/mail"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/notifytest"
)

var ctx = context.Background()

var email = notifymail.Email{
	To: "ana@example.com", ToName: "Ana Souza", Subject: "Fatura paga — nº 42",
	Text: "Olá, Ana!\nSua fatura foi paga.", HTML: "<p>Olá, <b>Ana</b>!</p>",
	Unsubscribe: "https://app.example.com/notifications/unsubscribe?token=abc", ID: "dlv-1",
}

func TestSMTPStartTLSMultipart(t *testing.T) {
	srv := notifytest.NewSMTPServer(t, true, false)
	s := &notifymail.SMTP{Host: "127.0.0.1", Port: srv.Port(), From: "App <no-reply@example.com>", Username: "u", Password: "p", TLSConfig: srv.ClientTLS}
	if err := s.Send(ctx, email); err != nil {
		t.Fatal(err)
	}
	got := srv.Messages()
	if len(got) != 1 || !got[0].TLS || got[0].To != "ana@example.com" || got[0].From != "no-reply@example.com" || !strings.Contains(got[0].Auth, "u\x00p") {
		t.Fatalf("server got %+v", got)
	}
	m := notifytest.ParseMail(t, got[0].Data)
	if m.Subject != email.Subject || strings.TrimSpace(strings.ReplaceAll(m.Text, "\r\n", "\n")) != "Olá, Ana!\nSua fatura foi paga." || m.HTML != email.HTML {
		t.Fatalf("parsed %+v", m)
	}
	if m.Header.Get("List-Unsubscribe") != "<"+email.Unsubscribe+">" || m.Header.Get("List-Unsubscribe-Post") != "List-Unsubscribe=One-Click" {
		t.Fatalf("unsubscribe headers %v", m.Header)
	}
	if m.Header.Get("Message-Id") != "<dlv-1@example.com>" {
		t.Fatalf("Message-ID %q", m.Header.Get("Message-Id"))
	}
	if to, _ := mail.ParseAddress(m.Header.Get("To")); to.Name != "Ana Souza" {
		t.Fatalf("To %q", m.Header.Get("To"))
	}
}

func TestSMTPTenantSenderAndDKIM(t *testing.T) {
	srv := notifytest.NewSMTPServer(t, true, false)
	s := &notifymail.SMTP{Host: "127.0.0.1", Port: srv.Port(), From: "App <no-reply@example.com>", TLSConfig: srv.ClientTLS}
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	e := email
	e.From, e.DKIM = "Acme Cloud <alerts@acme.example>", &notifymail.DKIM{Domain: "acme.example", Selector: "berth", Key: key}
	if err := s.Send(ctx, e); err != nil {
		t.Fatal(err)
	}
	got := srv.Messages()
	if len(got) != 1 || got[0].From != "alerts@acme.example" {
		t.Fatalf("envelope %+v", got)
	}
	m := notifytest.ParseMail(t, got[0].Data)
	if from, _ := mail.ParseAddress(m.Header.Get("From")); from == nil || from.Address != "alerts@acme.example" || from.Name != "Acme Cloud" {
		t.Fatalf("From %q", m.Header.Get("From"))
	}
	if sig := m.Header.Get("DKIM-Signature"); !strings.Contains(sig, "d=acme.example; s=berth;") || m.Header.Get("Message-Id") != "<dlv-1@acme.example>" {
		t.Fatalf("DKIM-Signature %q, Message-ID %q", sig, m.Header.Get("Message-Id"))
	}
	for _, bad := range []string{"alerts@acme.example\r\nBcc: x@y.example", "not an address", "Acme <a@b>"} {
		e.From = bad
		if err := s.Send(ctx, e); !errors.Is(err, notifymail.ErrInvalidAddress) && !errors.Is(err, notifymail.ErrInvalidHeader) {
			t.Fatalf("From %q: %v", e.From, err)
		}
	}
}

func TestSMTPImplicitTLSAndPlainText(t *testing.T) {
	srv := notifytest.NewSMTPServer(t, false, true)
	s, err := notifymail.ParseURL("smtps://127.0.0.1:"+itoa(srv.Port()), "no-reply@example.com")
	if err != nil {
		t.Fatal(err)
	}
	s.TLSConfig = srv.ClientTLS
	plain := email
	plain.HTML, plain.Unsubscribe = "", ""
	if err := s.Send(ctx, plain); err != nil {
		t.Fatal(err)
	}
	m := notifytest.ParseMail(t, srv.Messages()[0].Data)
	if m.HTML != "" || !strings.Contains(m.Text, "Sua fatura") || m.Header.Get("List-Unsubscribe") != "" {
		t.Fatalf("plain %+v", m)
	}
}

func TestSMTPRefusals(t *testing.T) {
	srv := notifytest.NewSMTPServer(t, false, false)
	// A remote server without STARTTLS is refused; loopback is allowed.
	remote := &notifymail.SMTP{Host: "localhost.example", Port: srv.Port(), From: "no-reply@example.com", Timeout: time.Second}
	if err := remote.Send(ctx, email); err == nil {
		t.Fatal("remote plaintext accepted")
	}
	local := &notifymail.SMTP{Host: "127.0.0.1", Port: srv.Port(), From: "no-reply@example.com"}
	bounce := email
	bounce.To = "bounce@example.com"
	err := local.Send(ctx, bounce)
	if err == nil || !notifymail.PermanentSMTP(err) {
		t.Fatalf("550: %v", err)
	}
	for _, bad := range []notifymail.Email{
		{To: "ana@example.com\r\nBcc: x@evil.test", Subject: "x"},
		{To: "Ana <ana@example.com>", Subject: "x"},
		{To: "ana@example.com", Subject: "Hi\r\nBcc: x@evil.test"},
		{To: "ana@example.com", Subject: "x", ToName: "Ana\nBcc: x"},
		{To: "ana@example.com", Subject: "x", Unsubscribe: "javascript:alert(1)"},
		{To: "ana@example.com", Subject: "x", Unsubscribe: "https://x.test/u>\r\nBcc: y"},
	} {
		err := local.Send(ctx, bad)
		if !errors.Is(err, notifymail.ErrInvalidAddress) && !errors.Is(err, notifymail.ErrInvalidHeader) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if len(srv.Messages()) != 0 {
		t.Fatal("a refused message reached the server")
	}
	for _, raw := range []string{"http://x", "smtp://", "smtp://h?from=not-an-address", "smtp://h:port"} {
		if _, err := notifymail.ParseURL(raw, ""); err == nil {
			t.Errorf("ParseURL(%q) accepted", raw)
		}
	}
}

func TestLogSender(t *testing.T) {
	if err := (notifymail.LogSender{}).Send(ctx, notifymail.Email{To: "x", Subject: "s"}); !errors.Is(err, notifymail.ErrInvalidAddress) {
		t.Fatalf("LogSender checks too: %v", err)
	}
}

func FuzzRenderHeaders(f *testing.F) {
	f.Add("ana@example.com", "Ana", "Hello", "dlv-1")
	f.Add("a@b.co", "A\r\nBcc: x", "S\nX: y", "<id>")
	from := &mail.Address{Address: "no-reply@example.com"}
	f.Fuzz(func(t *testing.T, to, name, subject, id string) {
		e := notifymail.Email{To: to, ToName: name, Subject: subject, ID: id, Text: "x"}
		if e.Check() != nil {
			return
		}
		raw := notifymail.Render(from, e, time.Unix(0, 0))
		head, _, _ := strings.Cut(string(raw), "\r\n\r\n")
		// Every header line is one of ours: no injected header.
		for _, line := range strings.Split(head, "\r\n") {
			k, _, ok := strings.Cut(line, ":")
			if !ok || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				continue
			}
			switch k {
			case "From", "To", "Subject", "Date", "Message-ID", "MIME-Version", "Content-Type", "Content-Transfer-Encoding":
			default:
				t.Fatalf("injected header %q", line)
			}
		}
	})
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestParseURLHidesPassword(t *testing.T) {
	_, err := notifymail.ParseURL("smtp://user:hunter2-secret@host:587/%zz", "a@b.co")
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("err %v", err)
	}
}
