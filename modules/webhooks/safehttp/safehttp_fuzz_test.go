package safehttp_test

import (
	"net/netip"
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/safehttp"
)

// FuzzValidateURL: whatever it accepts is https, has a host, no user info,
// no fragment, and a literal IP host is public.
func FuzzValidateURL(f *testing.F) {
	for _, s := range []string{"https://example.com/hook", "https://user:pw@example.com", "https://127.0.0.1/x",
		"https://[::ffff:10.0.0.1]/", "https://0x7f.1/", "https://example.com#frag", "http://example.com", "https://example.com:0/",
		"https://%31%32%37.0.0.1/", "https://example.com\r\nX: y", "https://[64:ff9b::a00:1]/"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := safehttp.ValidateURL(raw, safehttp.Options{})
		if err != nil {
			return
		}
		if u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
			t.Fatalf("accepted %q → %v", raw, u)
		}
		if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !safehttp.IsPublic(ip) {
			t.Fatalf("accepted private literal %q", raw)
		}
	})
}
