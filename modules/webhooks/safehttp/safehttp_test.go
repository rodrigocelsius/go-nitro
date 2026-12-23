package safehttp

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIsPublic(t *testing.T) {
	blockedAddrs := []string{
		"0.0.0.0", "0.1.2.3", "10.0.0.1", "10.255.255.255", "100.64.0.1", "100.127.255.254", "127.0.0.1", "127.1.2.3",
		"169.254.169.254", "169.254.0.1", "172.16.0.1", "172.31.255.255", "192.0.0.8", "192.0.2.1", "192.88.99.1",
		"192.168.1.1", "198.18.0.1", "198.19.255.255", "198.51.100.7", "203.0.113.9", "224.0.0.1", "239.255.255.250",
		"240.0.0.1", "255.255.255.255",
		"::", "::1", "::127.0.0.1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "::ffff:0:a00:1",
		"64:ff9b::7f00:1", "64:ff9b::808:808", "64:ff9b:1::1", "100::1", "2001::1", "2001:0:4136:e378:8000:63bf:3fff:fdd2",
		"2001:10::1", "2001:db8::1", "2002:7f00:1::1", "2002:c0a8:101::1", "3fff::1", "5f00::1", "fc00::1", "fd12:3456::1",
		"fe80::1", "febf::1", "fec0::1", "ff02::1", "ff05::1:3",
	}
	for _, s := range blockedAddrs {
		if IsPublic(netip.MustParseAddr(s)) {
			t.Errorf("%s judged public", s)
		}
	}
	public := []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "100.63.255.255", "100.128.0.1", "172.15.255.255", "172.32.0.1",
		"192.167.255.255", "192.169.0.1", "198.17.255.255", "198.20.0.1", "223.255.255.255",
		"::ffff:8.8.8.8", "2606:4700:4700::1111", "2001:4860:4860::8888", "2a00:1450:4001::1", "2001:200::1"}
	for _, s := range public {
		if !IsPublic(netip.MustParseAddr(s)) {
			t.Errorf("%s judged private", s)
		}
	}
	if IsPublic(netip.Addr{}) || IsPublic(netip.MustParseAddr("fe80::1%eth0")) || IsPublic(netip.MustParseAddr("2606:4700::1%1")) {
		t.Error("invalid or zoned address judged public")
	}
}

func FuzzIsPublic(f *testing.F) {
	for _, s := range []string{"127.0.0.1", "::ffff:10.0.0.1", "8.8.8.8", "64:ff9b::a00:1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		a, err := netip.ParseAddr(s)
		if err != nil || !IsPublic(a) {
			return
		}
		// A public verdict never covers a loopback, private, link-local,
		// multicast or unspecified address, mapped or not.
		u := a.Unmap()
		if u.IsLoopback() || u.IsPrivate() || u.IsLinkLocalUnicast() || u.IsMulticast() || u.IsUnspecified() || u.IsLinkLocalMulticast() {
			t.Fatalf("%s judged public", s)
		}
	})
}

func TestValidateURL(t *testing.T) {
	ok := []string{"https://example.com/hook", "https://api.example.com:8443/a?b=c", "https://8.8.8.8/x", "https://[2606:4700:4700::1111]/x",
		"https://1password.com/x", "https://0x.example/x", "https://123.example.com/x", "https://example.123a/x"}
	for _, s := range ok {
		if _, err := ValidateURL(s, Options{}); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	bad := map[string]error{
		"":                                     ErrInvalidURL,
		"http://example.com":                   ErrInvalidURL,
		"ftp://example.com":                    ErrInvalidURL,
		"https://user:pw@example.com":          ErrInvalidURL,
		"https://example.com/#frag":            ErrInvalidURL,
		"https://example.com:0/":               ErrInvalidURL,
		"https://example.com:99999/":           ErrInvalidURL,
		"https://exa mple.com/":                ErrInvalidURL,
		"https://example.com/\r\nX-A: b":       ErrInvalidURL,
		"https:///path":                        ErrInvalidURL,
		"https:example.com":                    ErrInvalidURL,
		"https://" + strings.Repeat("a", 2050): ErrInvalidURL,
		"https://127.0.0.1/":                   ErrBlockedAddress,
		"https://169.254.169.254/latest":       ErrBlockedAddress,
		"https://[::1]/":                       ErrBlockedAddress,
		"https://[::ffff:127.0.0.1]/":          ErrBlockedAddress,
		"https://[fe80::1%25eth0]/":            ErrBlockedAddress,
		"https://localhost/":                   ErrBlockedAddress,
		"https://api.localhost./":              ErrBlockedAddress,
		"https://intranet/":                    ErrBlockedAddress,
		"https://0x7f.0.0.1/":                  ErrBlockedAddress, // inet_aton forms
		"https://127.1/":                       ErrBlockedAddress,
		"https://0177.0.0.1/":                  ErrBlockedAddress,
		"https://127.000.000.001/":             ErrBlockedAddress,
		"https://8.8.8.010/":                   ErrBlockedAddress, // 8.8.8.8 or 8.8.8.10: ambiguous
		"https://2130706433/":                  ErrBlockedAddress,
		"https://0x7f000001/":                  ErrBlockedAddress,
		"https://example.0x/":                  ErrBlockedAddress,
	}
	for s, want := range bad {
		_, err := ValidateURL(s, Options{})
		if want == nil {
			continue
		}
		if !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", s, err, want)
		}
	}
	if _, err := ValidateURL("http://localhost:8080/x", Options{AllowHTTP: true, AllowPrivate: true}); err != nil {
		t.Errorf("development: %v", err)
	}
	if _, err := ValidateURL("https://10.1.2.3/x", Options{Allow: []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16")}}); err != nil {
		t.Errorf("allow list: %v", err)
	}
}

func TestClientRefusesPrivateAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "secret") }))
	defer srv.Close()
	c := Client(Options{AllowHTTP: true})
	for _, u := range []string{srv.URL, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)} {
		_, err := c.Get(u)
		if !errors.Is(err, ErrBlockedAddress) {
			t.Fatalf("%s: %v", u, err)
		}
	}
	// Development lets it through.
	resp, err := Client(Options{AllowHTTP: true, AllowPrivate: true}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	// The allow list too.
	resp, err = Client(Options{AllowHTTP: true, Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	var hit atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit.Store(true) }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/internal", http.StatusFound)
	}))
	defer srv.Close()
	resp, err := Client(Options{AllowHTTP: true, AllowPrivate: true}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || hit.Load() {
		t.Fatalf("status %d, followed %v", resp.StatusCode, hit.Load())
	}
}

func TestClientRefusesPlainHTTP(t *testing.T) {
	_, err := Client(Options{AllowPrivate: true}).Get("http://example.com/")
	if !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("http without AllowHTTP: %v", err)
	}
}

func TestClientIgnoresProxyEnvironment(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	resp, err := Client(Options{AllowHTTP: true, AllowPrivate: true}).Get(srv.URL)
	if err != nil {
		t.Fatalf("went through the environment proxy: %v", err)
	}
	resp.Body.Close()
}

// fakeDNS answers A queries for any name with the next address of answers
// (the last one repeats) and AAAA queries with nothing.
func fakeDNS(t *testing.T, answers ...string) *net.Resolver {
	var n atomic.Int32
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			for {
				var l [2]byte
				if _, err := io.ReadFull(server, l[:]); err != nil {
					return
				}
				q := make([]byte, binary.BigEndian.Uint16(l[:]))
				if _, err := io.ReadFull(server, q); err != nil {
					return
				}
				end := 12
				for q[end] != 0 {
					end += int(q[end]) + 1
				}
				end += 5 // root label, qtype, qclass
				qtype := binary.BigEndian.Uint16(q[end-4:])
				resp := append([]byte{}, q[:end]...)
				resp[2], resp[3] = 0x81, 0x80
				binary.BigEndian.PutUint16(resp[6:], 0)
				binary.BigEndian.PutUint16(resp[8:], 0)
				binary.BigEndian.PutUint16(resp[10:], 0)
				if qtype == 1 {
					i := min(int(n.Add(1))-1, len(answers)-1)
					ip := netip.MustParseAddr(answers[i]).As4()
					binary.BigEndian.PutUint16(resp[6:], 1)
					resp = append(resp, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4)
					resp = append(resp, ip[:]...)
				}
				out := binary.BigEndian.AppendUint16(nil, uint16(len(resp)))
				if _, err := server.Write(append(out, resp...)); err != nil {
					return
				}
			}
		}()
		return client, nil
	}}
}

func TestDNSRebinding(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":"):]
	// The name looks public when the URL is saved, then resolves to loopback.
	r := fakeDNS(t, "93.184.216.34", "127.0.0.1")
	o := Options{AllowHTTP: true, Resolver: r}
	if err := LookupCheck(context.Background(), "rebind.example.com", o); err != nil {
		t.Fatalf("first answer: %v", err)
	}
	_, err := Client(o).Get("http://rebind.example.com" + port + "/")
	if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("rebound name: %v", err)
	}
	if err := LookupCheck(context.Background(), "rebind.example.com", Options{Resolver: fakeDNS(t, "10.0.0.1")}); !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("LookupCheck private: %v", err)
	}
}

func TestDialerAndResolve(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := Dialer(Options{}).Dial("tcp", ln.Addr().String()); !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("loopback: %v", err)
	}
	c, err := Dialer(Options{AllowPrivate: true}).Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("allowed: %v", err)
	}
	c.Close()
	ctx := context.Background()
	for _, h := range []string{"127.0.0.1", "169.254.169.254", "::1", "localhost"} {
		if _, err := Resolve(ctx, h, Options{}); err == nil {
			t.Errorf("%s resolved", h)
		}
	}
	if a, err := Resolve(ctx, "8.8.8.8", Options{}); err != nil || a.String() != "8.8.8.8" {
		t.Fatalf("public literal: %v %v", a, err)
	}
	if a, err := Resolve(ctx, "127.0.0.1", Options{AllowPrivate: true}); err != nil || !a.IsLoopback() {
		t.Fatalf("allowed literal: %v %v", a, err)
	}
}
