package mail

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// DKIM signs messages for a domain (RFC 6376, relaxed/relaxed
// canonicalization): rsa-sha256 with an RSA key, ed25519-sha256 with an
// Ed25519 key (RFC 8463). Receivers find the public key in the TXT record
// <Selector>._domainkey.<Domain> (see DKIMRecord).
type DKIM struct {
	Domain   string
	Selector string
	// Key is an *rsa.PrivateKey (2048 bits or more) or an ed25519.PrivateKey.
	Key crypto.Signer
}

// ErrDKIM reports an unusable DKIM configuration.
var ErrDKIM = errors.New("mail: invalid DKIM signer")

// dkimHeaders are signed when present; From always is.
var dkimHeaders = []string{"From", "To", "Subject", "Date", "Message-ID", "MIME-Version", "Content-Type",
	"Content-Transfer-Encoding", "List-Unsubscribe", "List-Unsubscribe-Post"}

var (
	dkimLabel  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	foldedWSP  = regexp.MustCompile(`[ \t]+`)
	headerLine = regexp.MustCompile(`^[!-9;-~]+:`)
)

func dkimName(s string, labels int) bool {
	parts := strings.Split(s, ".")
	if len(parts) < labels || len(s) > 253 {
		return false
	}
	for _, p := range parts {
		if !dkimLabel.MatchString(p) {
			return false
		}
	}
	return true
}

func (d *DKIM) algorithm() (string, crypto.Hash, error) {
	switch k := d.Key.(type) {
	case *rsa.PrivateKey:
		if k.N.BitLen() < 2048 {
			return "", 0, fmt.Errorf("%w: RSA keys need 2048 bits or more", ErrDKIM)
		}
		return "rsa-sha256", crypto.SHA256, nil
	case ed25519.PrivateKey:
		return "ed25519-sha256", crypto.Hash(0), nil
	}
	return "", 0, fmt.Errorf("%w: the key is neither RSA nor Ed25519", ErrDKIM)
}

func (d *DKIM) check() error {
	if !dkimName(d.Domain, 2) || !dkimName(d.Selector, 1) {
		return fmt.Errorf("%w: domain %q, selector %q", ErrDKIM, d.Domain, d.Selector)
	}
	_, _, err := d.algorithm()
	return err
}

// DKIMRecord is the TXT record that publishes pub: "v=DKIM1; k=rsa; p=…".
func DKIMRecord(pub crypto.PublicKey) (string, error) {
	switch k := pub.(type) {
	case *rsa.PublicKey:
		der, err := x509.MarshalPKIXPublicKey(k)
		if err != nil {
			return "", err
		}
		return "v=DKIM1; k=rsa; p=" + base64.StdEncoding.EncodeToString(der), nil
	case ed25519.PublicKey:
		return "v=DKIM1; k=ed25519; p=" + base64.StdEncoding.EncodeToString(k), nil
	}
	return "", fmt.Errorf("%w: the key is neither RSA nor Ed25519", ErrDKIM)
}

// Sign returns msg (an RFC 5322 message with CRLF line ends, such as
// Render's) with a DKIM-Signature header in front.
func (d *DKIM) Sign(msg []byte, now time.Time) ([]byte, error) {
	if err := d.check(); err != nil {
		return nil, err
	}
	algo, hash, _ := d.algorithm()
	head, body, ok := bytes.Cut(msg, []byte("\r\n\r\n"))
	if !ok {
		head, body = bytes.TrimSuffix(msg, []byte("\r\n")), nil
	}
	fields := headerFields(string(head))
	bh := sha256.Sum256(RelaxedBody(body))
	var names []string
	var canon strings.Builder
	used := map[int]bool{}
	for _, name := range dkimHeaders {
		// the last instance of a field is signed first (RFC 6376 5.4.2)
		for i := len(fields) - 1; i >= 0; i-- {
			if !used[i] && strings.EqualFold(fields[i].name, name) {
				used[i] = true
				names = append(names, strings.ToLower(name))
				canon.WriteString(relaxedHeader(fields[i].name, fields[i].value))
				break
			}
		}
	}
	if len(names) == 0 || names[0] != "from" {
		return nil, fmt.Errorf("%w: the message has no From", ErrDKIM)
	}
	value := fmt.Sprintf("v=1; a=%s; c=relaxed/relaxed; d=%s; s=%s; t=%d; h=%s; bh=%s; b=", algo, d.Domain, d.Selector,
		now.Unix(), strings.Join(names, ":"), base64.StdEncoding.EncodeToString(bh[:]))
	canon.WriteString(strings.TrimSuffix(relaxedHeader("DKIM-Signature", value), "\r\n"))
	digest := sha256.Sum256([]byte(canon.String()))
	sig, err := d.Key.Sign(rand.Reader, digest[:], hash)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(msg)+len(value)+512)
	out = append(out, "DKIM-Signature: "+value+base64.StdEncoding.EncodeToString(sig)+"\r\n"...)
	return append(out, msg...), nil
}

type headerField struct{ name, value string }

// headerFields splits a header block into its fields, folded lines kept
// in the value.
func headerFields(head string) []headerField {
	var out []headerField
	for _, line := range strings.Split(head, "\r\n") {
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(out) > 0 {
			out[len(out)-1].value += "\r\n" + line
			continue
		}
		if !headerLine.MatchString(line) {
			continue
		}
		name, value, _ := strings.Cut(line, ":")
		out = append(out, headerField{name, value})
	}
	return out
}

// relaxedHeader is the relaxed canonical form of one field (RFC 6376 3.4.2).
func relaxedHeader(name, value string) string {
	value = strings.NewReplacer("\r\n", "", "\n", "").Replace(value)
	value = strings.Trim(foldedWSP.ReplaceAllString(value, " "), " ")
	return strings.ToLower(strings.TrimRight(name, " \t")) + ":" + value + "\r\n"
}

// RelaxedBody is the relaxed canonical form of a body (RFC 6376 3.4.4).
func RelaxedBody(body []byte) []byte {
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(foldedWSP.ReplaceAllString(l, " "), " ")
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return nil
	}
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}
