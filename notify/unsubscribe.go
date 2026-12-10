package notify

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
)

// UnsubscribePath is where one-click unsubscribe is served, under
// Config.AppURL, until Mount says otherwise (prefix + "/unsubscribe").
const UnsubscribePath = "/notifications/unsubscribe"

func (n *Notify) key(purpose string) []byte {
	m := hmac.New(sha256.New, []byte(n.cfg.Secret))
	m.Write([]byte("notify/" + purpose))
	return m.Sum(nil)
}

// UnsubscribeToken signs tenant, recipient and category: whoever holds it
// may turn that category's e-mail off, nothing else.
func (n *Notify) UnsubscribeToken(tenantID, recipientID, category string) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte("1\x00" + tenantID + "\x00" + recipientID + "\x00" + category))
	m := hmac.New(sha256.New, n.key("unsubscribe"))
	m.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// ParseUnsubscribeToken checks a token from UnsubscribeToken.
func (n *Notify) ParseUnsubscribeToken(token string) (tenantID, recipientID, category string, err error) {
	payload, sig, ok := strings.Cut(token, ".")
	// base64 decoding skips \r and \n: refuse them, so one token has one form.
	if !ok || len(token) > 2048 || strings.ContainsAny(token, "\r\n") {
		return "", "", "", ErrTokenInvalid
	}
	got, err := base64.RawURLEncoding.Strict().DecodeString(sig)
	if err != nil {
		return "", "", "", ErrTokenInvalid
	}
	m := hmac.New(sha256.New, n.key("unsubscribe"))
	m.Write([]byte(payload))
	if !hmac.Equal(got, m.Sum(nil)) {
		return "", "", "", ErrTokenInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", "", "", ErrTokenInvalid
	}
	parts := strings.Split(string(raw), "\x00")
	if len(parts) != 4 || parts[0] != "1" || parts[2] == "" || parts[3] == "" {
		return "", "", "", ErrTokenInvalid
	}
	return parts[1], parts[2], parts[3], nil
}

func (n *Notify) unsubscribeURL(tenantID, recipientID, category string) string {
	path := UnsubscribePath
	if p := n.unsub.Load(); p != nil {
		path = *p
	}
	return n.cfg.AppURL + path + "?token=" + url.QueryEscape(n.UnsubscribeToken(tenantID, recipientID, category))
}
