package identity_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
)

type smtpReceived struct {
	From, To, Auth string
	TLS            bool
	Data           []byte
}

// fakeSMTP is a minimal ESMTP server: EHLO, STARTTLS, AUTH PLAIN, MAIL,
// RCPT, DATA, QUIT.
type fakeSMTP struct {
	ln       net.Listener
	tls      *tls.Config
	startTLS bool
	mu       sync.Mutex
	got      []smtpReceived
}

func newFakeSMTP(t *testing.T, startTLS, implicit bool) (*fakeSMTP, *tls.Config) {
	t.Helper()
	srvTLS, clientTLS := testTLS(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if implicit {
		ln = tls.NewListener(ln, srvTLS)
	}
	s := &fakeSMTP{ln: ln, tls: srvTLS, startTLS: startTLS}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.handle(c, implicit)
		}
	}()
	return s, clientTLS
}

func (s *fakeSMTP) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *fakeSMTP) messages() []smtpReceived {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]smtpReceived(nil), s.got...)
}

func (s *fakeSMTP) handle(conn net.Conn, isTLS bool) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	tp := textproto.NewConn(conn)
	var cur smtpReceived
	cur.TLS = isTLS
	_ = tp.PrintfLine("220 fake ESMTP")
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		verb, arg, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO", "HELO":
			lines := []string{"fake"}
			if s.startTLS && !cur.TLS {
				lines = append(lines, "STARTTLS")
			}
			lines = append(lines, "AUTH PLAIN", "8BITMIME")
			for i, l := range lines {
				sep := "-"
				if i == len(lines)-1 {
					sep = " "
				}
				_ = tp.PrintfLine("250%s%s", sep, l)
			}
		case "STARTTLS":
			_ = tp.PrintfLine("220 go ahead")
			tc := tls.Server(conn, s.tls)
			if tc.Handshake() != nil {
				return
			}
			conn, tp, cur.TLS = tc, textproto.NewConn(tc), true
		case "AUTH":
			_, b64, _ := strings.Cut(arg, " ")
			raw, _ := base64.StdEncoding.DecodeString(b64)
			cur.Auth = string(raw)
			_ = tp.PrintfLine("235 ok")
		case "MAIL":
			cur.From = strings.Trim(strings.TrimPrefix(arg, "FROM:"), "<>")
			if i := strings.Index(cur.From, ">"); i >= 0 {
				cur.From = cur.From[:i]
			}
			_ = tp.PrintfLine("250 ok")
		case "RCPT":
			cur.To = strings.Trim(strings.TrimPrefix(arg, "TO:"), "<>")
			_ = tp.PrintfLine("250 ok")
		case "DATA":
			_ = tp.PrintfLine("354 send")
			data, err := tp.ReadDotBytes()
			if err != nil {
				return
			}
			cur.Data = data
			s.mu.Lock()
			s.got = append(s.got, cur)
			s.mu.Unlock()
			_ = tp.PrintfLine("250 queued")
		case "QUIT":
			_ = tp.PrintfLine("221 bye")
			return
		default:
			_ = tp.PrintfLine("502 unsupported")
		}
	}
}

// testTLS returns a server config with a fresh self-signed cert for
// 127.0.0.1 and a client config trusting it.
func testTLS(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake smtp"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}},
		&tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
}

func parseMail(t *testing.T, data []byte) (subject, body string, h mail.Header) {
	t.Helper()
	m, err := mail.ReadMessage(bufio.NewReader(strings.NewReader(string(data))))
	if err != nil {
		t.Fatal(err)
	}
	subject, err = new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(quotedprintable.NewReader(m.Body))
	if err != nil {
		t.Fatal(err)
	}
	return subject, string(raw), m.Header
}

var smtpMsg = identity.Message{
	To: "ana@example.com", Kind: identity.MailResetPassword, Subject: "Redefinição de senha\r\nBcc: x@evil.test",
	Text: "Olá, Ana!\nUse o link: https://app.example.com/reset-password?token=abc=def",
}

func TestSMTPPlainLoopback(t *testing.T) {
	srv, _ := newFakeSMTP(t, false, false)
	m := &identity.SMTPMailer{Host: "127.0.0.1", Port: srv.port(), From: "no-reply@example.com"}
	if err := m.Send(context.Background(), smtpMsg); err != nil {
		t.Fatal(err)
	}
	got := srv.messages()
	if len(got) != 1 || got[0].From != "no-reply@example.com" || got[0].To != "ana@example.com" || got[0].TLS {
		t.Fatalf("got %+v", got)
	}
	subject, body, h := parseMail(t, got[0].Data)
	if subject != "Redefinição de senha Bcc: x@evil.test" || h.Get("Bcc") != "" {
		t.Fatalf("subject %q (header injection?) bcc %q", subject, h.Get("Bcc"))
	}
	// textproto's dot reader turns CRLF into LF.
	if body != "Olá, Ana!\nUse o link: https://app.example.com/reset-password?token=abc=def\n" {
		t.Fatalf("body %q", body)
	}
	if h.Get("X-Identity-Kind") != string(identity.MailResetPassword) || !strings.HasSuffix(h.Get("Message-Id"), "@example.com>") {
		t.Fatalf("headers %v", h)
	}
}

func TestSMTPStartTLSAndAuth(t *testing.T) {
	srv, clientTLS := newFakeSMTP(t, true, false)
	m := &identity.SMTPMailer{Host: "127.0.0.1", Port: srv.port(), From: "no-reply@example.com",
		Username: "mailer", Password: "s3cret", TLSConfig: clientTLS}
	if err := m.Send(context.Background(), smtpMsg); err != nil {
		t.Fatal(err)
	}
	got := srv.messages()
	if len(got) != 1 || !got[0].TLS || got[0].Auth != "\x00mailer\x00s3cret" {
		t.Fatalf("got %+v", got)
	}
}

func TestSMTPImplicitTLS(t *testing.T) {
	srv, clientTLS := newFakeSMTP(t, false, true)
	m := &identity.SMTPMailer{Host: "127.0.0.1", Port: srv.port(), From: "no-reply@example.com",
		ImplicitTLS: true, TLSConfig: clientTLS, Timeout: 5 * time.Second}
	if err := m.Send(context.Background(), smtpMsg); err != nil {
		t.Fatal(err)
	}
	if got := srv.messages(); len(got) != 1 || !got[0].TLS {
		t.Fatalf("got %+v", got)
	}
}

func TestSMTPRejects(t *testing.T) {
	srv, _ := newFakeSMTP(t, true, false)
	m := &identity.SMTPMailer{Host: "127.0.0.1", Port: srv.port(), From: "no-reply@example.com"}
	for _, to := range []string{"ana@example.com\r\nRCPT TO:<x@evil.test>", "not-an-address"} {
		bad := smtpMsg
		bad.To = to
		if err := m.Send(context.Background(), bad); err == nil {
			t.Fatalf("accepted recipient %q", to)
		}
	}
	// STARTTLS offered but the certificate is not trusted: no fallback to plaintext.
	if err := m.Send(context.Background(), smtpMsg); err == nil {
		t.Fatal("sent over an unverified TLS connection")
	}
	if len(srv.messages()) != 0 {
		t.Fatal("server received mail")
	}
	closed := &identity.SMTPMailer{Host: "127.0.0.1", Port: 1, From: "no-reply@example.com", Timeout: time.Second}
	if err := closed.Send(context.Background(), smtpMsg); err == nil {
		t.Fatal("no error dialing a closed port")
	}
}

func TestNewSMTPMailerURL(t *testing.T) {
	m, err := identity.NewSMTPMailerURL("smtp://user:p%40ss@mail.example.com?from=App+%3Cno-reply@example.com%3E", "")
	if err != nil {
		t.Fatal(err)
	}
	if m.Host != "mail.example.com" || m.Port != 587 || m.ImplicitTLS || m.Username != "user" || m.Password != "p@ss" || m.From != "App <no-reply@example.com>" {
		t.Fatalf("%+v", m)
	}
	m, err = identity.NewSMTPMailerURL("smtps://mail.example.com:2465?insecure=true", "no-reply@example.com")
	if err != nil || m.Port != 2465 || !m.ImplicitTLS || !m.Insecure || m.From != "no-reply@example.com" {
		t.Fatalf("%+v %v", m, err)
	}
	for _, bad := range []string{"http://mail.example.com", "smtp://", "smtp://mail.example.com:abc", "smtp://mail.example.com", "::"} {
		if _, err := identity.NewSMTPMailerURL(bad, ""); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// TestSMTPFromConfig wires SMTP_URL into New: registering sends the
// verification mail through the server.
func TestSMTPFromConfig(t *testing.T) {
	srv, _ := newFakeSMTP(t, false, false)
	id, err := identity.New(identity.Config{
		Secret: identitytest.Secret, AppURL: "https://app.example.com", Development: true,
		SMTPURL: "smtp://127.0.0.1:" + strconv.Itoa(srv.port()), MailFrom: "no-reply@example.com",
	}, identity.WithHasher(identitytest.FastHasher()))
	if err != nil {
		t.Fatal(err)
	}
	if err := id.Register(context.Background(), identity.RegisterInput{Email: "ana@example.com", Password: "correct horse battery"}, identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	id.Flush()
	got := srv.messages()
	if len(got) != 1 {
		t.Fatalf("got %d messages", len(got))
	}
	_, body, h := parseMail(t, got[0].Data)
	if h.Get("X-Identity-Kind") != string(identity.MailVerifyEmail) || !strings.Contains(body, "https://app.example.com/verify-email?token=") {
		t.Fatalf("body %q", body)
	}
}
