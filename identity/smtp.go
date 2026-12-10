package identity

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// SMTPMailer delivers messages over SMTP. Plain connections are upgraded
// with STARTTLS; a server without STARTTLS is refused unless it is on the
// loopback interface (a local relay) or Insecure is set.
type SMTPMailer struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	// ImplicitTLS dials TLS directly (port 465, smtps://).
	ImplicitTLS bool
	// Insecure allows plaintext to a remote server (never in production).
	Insecure bool
	Timeout  time.Duration // default 30s
	// TLSConfig overrides the TLS settings (tests: a private CA).
	TLSConfig *tls.Config
}

// NewSMTPMailerURL parses smtp://user:pass@host:587?from=no-reply@example.com
// (STARTTLS) or smtps://user:pass@host:465 (TLS). from may also be given
// here when the URL has none.
func NewSMTPMailerURL(raw, from string) (*SMTPMailer, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("identity: SMTP_URL: %w", err)
	}
	m := &SMTPMailer{Host: u.Hostname(), From: from}
	switch u.Scheme {
	case "smtp":
		m.Port = 587
	case "smtps":
		m.Port, m.ImplicitTLS = 465, true
	default:
		return nil, fmt.Errorf("identity: SMTP_URL scheme %q: use smtp:// or smtps://", u.Scheme)
	}
	if m.Host == "" {
		return nil, errors.New("identity: SMTP_URL has no host")
	}
	if p := u.Port(); p != "" {
		if m.Port, err = strconv.Atoi(p); err != nil {
			return nil, fmt.Errorf("identity: SMTP_URL port %q", p)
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

// sender parses From: "no-reply@example.com" or "App <no-reply@example.com>".
func (m *SMTPMailer) sender() (*mail.Address, error) {
	a, err := mail.ParseAddress(m.From)
	if err != nil || NormalizeEmail(a.Address) == "" {
		return nil, errors.New("identity: SMTP needs a valid sender (SMTP_FROM or ?from=)")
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

// Send implements Mailer.
func (m *SMTPMailer) Send(ctx context.Context, msg Message) error {
	if strings.ContainsAny(msg.To, "\r\n") || NormalizeEmail(msg.To) == "" {
		return errors.New("identity: invalid mail address")
	}
	from, err := m.sender()
	if err != nil {
		return err
	}
	timeout := m.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := net.JoinHostPort(m.Host, strconv.Itoa(m.Port))
	tlsCfg := m.TLSConfig
	if tlsCfg == nil {
		tlsCfg = &tls.Config{ServerName: m.Host, MinVersion: tls.VersionTLS12}
	}
	d := net.Dialer{}
	conn, err := d.DialContext(ctx, "tcp", addr)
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
			return fmt.Errorf("identity: SMTP server %s offers no STARTTLS", m.Host)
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
	if err := c.Rcpt(msg.To); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(render(from, msg)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// render builds the RFC 5322 message: UTF-8 text, quoted-printable.
func render(from *mail.Address, msg Message) []byte {
	var b bytes.Buffer
	domain := from.Address[strings.LastIndexByte(from.Address, '@')+1:]
	fmt.Fprintf(&b, "From: %s\r\n", from.String())
	fmt.Fprintf(&b, "To: %s\r\n", msg.To)
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", strings.NewReplacer("\r", "", "\n", " ").Replace(msg.Subject)))
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&b, "Message-ID: <%s@%s>\r\n", randomToken(), domain)
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n")
	if msg.Kind != "" {
		fmt.Fprintf(&b, "X-Identity-Kind: %s\r\n", msg.Kind)
	}
	b.WriteString("\r\n")
	qp := quotedprintable.NewWriter(&b)
	_, _ = qp.Write([]byte(strings.ReplaceAll(msg.Text, "\n", "\r\n")))
	_ = qp.Close()
	return b.Bytes()
}
