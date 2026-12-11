// Package mail sends e-mail for notify: SMTP with STARTTLS or implicit TLS,
// multipart text + HTML, Message-ID and one-click unsubscribe headers
// (RFC 8058). LogSender writes to the log instead (development).
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Email is one message to one address.
type Email struct {
	To     string
	ToName string
	// Subject is one line: CR and LF are refused.
	Subject string
	Text    string
	// HTML is optional; with it the message is multipart/alternative.
	HTML string
	// Unsubscribe is the one-click URL (List-Unsubscribe +
	// List-Unsubscribe-Post); "" for messages that cannot be turned off.
	Unsubscribe string
	// ID is a stable id (the delivery's): Message-ID is derived from it, so a
	// retried send carries the same Message-ID.
	ID string
	// From overrides the sender's From ("Name <addr>" or "addr"), such as a
	// tenant's own address; it is the envelope sender too, so the bounces
	// and the SPF check are its domain's. "" keeps the sender's.
	From string
	// DKIM signs the message (RFC 6376); nil sends it unsigned.
	DKIM *DKIM
}

// Sender delivers e-mail.
type Sender interface {
	Send(ctx context.Context, e Email) error
}

// SenderFunc adapts a function to Sender.
type SenderFunc func(ctx context.Context, e Email) error

func (f SenderFunc) Send(ctx context.Context, e Email) error { return f(ctx, e) }

// Errors that retrying will not fix.
var (
	ErrInvalidAddress = errors.New("mail: invalid address")
	ErrInvalidHeader  = errors.New("mail: control characters in a header")
)

// ValidAddress reports whether addr is a plain e-mail address
// ("ana@example.com", no display name, no CR/LF).
func ValidAddress(addr string) bool {
	if addr == "" || len(addr) > 254 || !utf8.ValidString(addr) || strings.ContainsAny(addr, "\r\n\x00") {
		return false
	}
	a, err := mail.ParseAddress(addr)
	if err != nil || a.Address != addr || a.Name != "" {
		return false
	}
	at := strings.LastIndexByte(addr, '@')
	return at > 0 && at < len(addr)-1 && strings.Contains(addr[at+1:], ".")
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 && r != '\t' || r == 0x7f {
			return true
		}
	}
	return false
}

// Check validates the parts that go into headers.
func (e Email) Check() error {
	if !ValidAddress(e.To) {
		return ErrInvalidAddress
	}
	if hasControl(e.Subject) || hasControl(e.ToName) || hasControl(e.ID) {
		return ErrInvalidHeader
	}
	if e.From != "" {
		if _, err := parseFrom(e.From); err != nil {
			return err
		}
	}
	if e.DKIM != nil {
		if err := e.DKIM.check(); err != nil {
			return err
		}
	}
	if e.Unsubscribe != "" {
		u, err := url.Parse(e.Unsubscribe)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || hasControl(e.Unsubscribe) || strings.ContainsAny(e.Unsubscribe, "<> ") {
			return ErrInvalidHeader
		}
	}
	return nil
}

// LogSender writes messages to a logger instead of sending them.
type LogSender struct {
	Logger *slog.Logger // nil = slog.Default()
}

func (l LogSender) Send(_ context.Context, e Email) error {
	if err := e.Check(); err != nil {
		return err
	}
	lg := l.Logger
	if lg == nil {
		lg = slog.Default()
	}
	lg.Info("mail (not sent: no SMTP)", "to", e.To, "from", e.From, "subject", e.Subject, "text", e.Text)
	return nil
}

// SMTP delivers over SMTP. Plain connections are upgraded with STARTTLS; a
// server without STARTTLS is refused unless it is on the loopback interface
// (a local relay) or Insecure is set.
type SMTP struct {
	Host     string
	Port     int
	Username string
	Password string
	// From is "no-reply@example.com" or "App <no-reply@example.com>".
	From string
	// ImplicitTLS dials TLS directly (port 465, smtps://).
	ImplicitTLS bool
	// Insecure allows plaintext to a remote server (never in production).
	Insecure bool
	Timeout  time.Duration // default 30s
	// TLSConfig overrides the TLS settings (tests: a private CA).
	TLSConfig *tls.Config
}

// ParseURL reads smtp://user:pass@host:587?from=no-reply@example.com
// (STARTTLS) or smtps://user:pass@host:465 (TLS); from is used when the URL
// has none.
func ParseURL(raw, from string) (*SMTP, error) {
	u, err := url.Parse(raw)
	if err != nil {
		// url.Error quotes the URL, password included: keep only the cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("mail: SMTP URL: %w", err)
	}
	m := &SMTP{Host: u.Hostname(), From: from}
	switch u.Scheme {
	case "smtp":
		m.Port = 587
	case "smtps":
		m.Port, m.ImplicitTLS = 465, true
	default:
		return nil, fmt.Errorf("mail: SMTP URL scheme %q: use smtp:// or smtps://", u.Scheme)
	}
	if m.Host == "" {
		return nil, errors.New("mail: SMTP URL has no host")
	}
	if p := u.Port(); p != "" {
		if m.Port, err = strconv.Atoi(p); err != nil {
			return nil, fmt.Errorf("mail: SMTP URL port %q", p)
		}
	}
	if u.User != nil {
		m.Username = u.User.Username()
		m.Password, _ = u.User.Password()
	}
	q := u.Query()
	if f := q.Get("from"); f != "" {
		m.From = f
	}
	m.Insecure = q.Get("insecure") == "true"
	if _, err := m.sender(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *SMTP) sender() (*mail.Address, error) {
	a, err := mail.ParseAddress(m.From)
	if err != nil || !ValidAddress(a.Address) || hasControl(a.Name) {
		return nil, errors.New("mail: SMTP needs a valid sender (from)")
	}
	return a, nil
}

// parseFrom reads an Email.From.
func parseFrom(s string) (*mail.Address, error) {
	if hasControl(s) {
		return nil, ErrInvalidHeader
	}
	a, err := mail.ParseAddress(s)
	if err != nil || !ValidAddress(a.Address) || hasControl(a.Name) {
		return nil, ErrInvalidAddress
	}
	return a, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// PermanentSMTP reports whether err is a 5xx reply (the server refused the
// message or the address): retrying will not help.
func PermanentSMTP(err error) bool {
	var te *textproto.Error
	return errors.As(err, &te) && te.Code >= 500 && te.Code < 600
}

// Send implements Sender.
func (m *SMTP) Send(ctx context.Context, e Email) error {
	if err := e.Check(); err != nil {
		return err
	}
	from, err := m.sender()
	if err != nil {
		return err
	}
	if e.From != "" {
		if from, err = parseFrom(e.From); err != nil {
			return err
		}
	}
	msg := Render(from, e, time.Now())
	if e.DKIM != nil {
		if msg, err = e.DKIM.Sign(msg, time.Now()); err != nil {
			return err
		}
	}
	timeout := m.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tlsCfg := m.TLSConfig
	if tlsCfg == nil {
		tlsCfg = &tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12}
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(m.Host, strconv.Itoa(m.Port)))
	if err != nil {
		return err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if m.ImplicitTLS {
		conn = tls.Client(conn, tlsCfg)
	}
	c, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer c.Close()
	if !m.ImplicitTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsCfg); err != nil {
				return err
			}
		} else if !m.Insecure && !isLoopback(m.Host) {
			return fmt.Errorf("mail: SMTP server %s offers no STARTTLS", m.Host)
		}
	}
	if m.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", m.Username, m.Password, m.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return err
	}
	if err := c.Rcpt(e.To); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func randomID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func qp(s string) []byte {
	var b bytes.Buffer
	w := quotedprintable.NewWriter(&b)
	_, _ = w.Write([]byte(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")))
	_ = w.Close()
	return b.Bytes()
}

// Render builds the RFC 5322 message: UTF-8, quoted-printable, text or
// multipart/alternative with HTML. Exposed for tests and custom senders.
func Render(from *mail.Address, e Email, now time.Time) []byte {
	var b bytes.Buffer
	domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
	to := (&mail.Address{Name: e.ToName, Address: e.To}).String()
	id := e.ID
	if id == "" {
		id = randomID()
	}
	fmt.Fprintf(&b, "From: %s\r\n", from.String())
	fmt.Fprintf(&b, "To: %s\r\n", to)
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", e.Subject))
	fmt.Fprintf(&b, "Date: %s\r\n", now.UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", strings.NewReplacer("<", "", ">", "", "@", "", " ", "").Replace(id), domain)
	if e.Unsubscribe != "" {
		fmt.Fprintf(&b, "List-Unsubscribe: <%s>\r\n", e.Unsubscribe)
		b.WriteString("List-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n")
	}
	b.WriteString("MIME-Version: 1.0\r\n")
	if e.HTML == "" {
		b.WriteString("Content-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		b.Write(qp(e.Text))
		return b.Bytes()
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, part := range []struct{ ct, s string }{{"text/plain", e.Text}, {"text/html", e.HTML}} {
		h := textproto.MIMEHeader{}
		h.Set("Content-Type", part.ct+"; charset=UTF-8")
		h.Set("Content-Transfer-Encoding", "quoted-printable")
		w, _ := mw.CreatePart(h)
		_, _ = w.Write(qp(part.s))
	}
	_ = mw.Close()
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", mw.Boundary())
	b.Write(body.Bytes())
	return b.Bytes()
}
