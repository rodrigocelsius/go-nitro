// Package safehttp is an HTTP client for URLs that users supply (webhook
// endpoints, callback URLs): it refuses to connect to private, loopback,
// link-local and other special-purpose addresses.
//
// The check runs on the address actually dialed (net.Dialer.Control), after
// DNS resolution and for every connection, so a host name that resolves to
// an internal address, or changes to one later (DNS rebinding), is refused.
// Redirects are not followed: the 3xx response is returned as is.
//
//	c := safehttp.Client(safehttp.Options{Timeout: 15 * time.Second})
//	u, err := safehttp.ValidateURL(raw, safehttp.Options{}) // when the URL is saved
//
// An outbound proxy (Options.Proxy) dials on its own: then the proxy must
// filter (e.g. smokescreen).
package safehttp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrBlockedAddress is returned when the destination is not a public address.
var ErrBlockedAddress = errors.New("safehttp: destination address is not allowed")

// ErrInvalidURL is returned by ValidateURL.
var ErrInvalidURL = errors.New("safehttp: invalid URL")

// Options configures Client and ValidateURL.
type Options struct {
	// Timeout bounds a whole request. Default 15s.
	Timeout time.Duration
	// AllowHTTP accepts http:// (local development).
	AllowHTTP bool
	// AllowPrivate disables the address check (tests, local development).
	AllowPrivate bool
	// Allow lists prefixes that are reachable even though not public (a
	// partner on a private link). Use sparingly.
	Allow []netip.Prefix
	// Proxy, when set, sends requests through an outbound proxy, which then
	// does the filtering. The environment's proxy settings are never used.
	Proxy func(*http.Request) (*url.URL, error)
	// Resolver resolves host names. Default net.DefaultResolver.
	Resolver *net.Resolver
}

func (o Options) allowed(a netip.Addr) bool {
	if o.AllowPrivate {
		return true
	}
	a = a.Unmap()
	for _, p := range o.Allow {
		if p.Contains(a) {
			return true
		}
	}
	return IsPublic(a)
}

// Client returns an *http.Client that only connects to allowed addresses,
// does not follow redirects and ignores proxy environment variables.
func Client(o Options) *http.Client {
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	d := Dialer(Options{Timeout: min(o.Timeout, 10*time.Second), AllowPrivate: o.AllowPrivate, Allow: o.Allow, Resolver: o.Resolver})
	tr := &http.Transport{
		Proxy:                  o.Proxy,
		DialContext:            d.DialContext,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           100,
		MaxIdleConnsPerHost:    4,
		IdleConnTimeout:        90 * time.Second,
		TLSHandshakeTimeout:    min(o.Timeout, 10*time.Second),
		ResponseHeaderTimeout:  o.Timeout,
		MaxResponseHeaderBytes: 64 << 10,
	}
	return &http.Client{
		Timeout:   o.Timeout,
		Transport: &schemeGuard{next: tr, allowHTTP: o.AllowHTTP},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Dialer returns a TCP dialer that only connects to allowed addresses,
// checked on the address dialed (after DNS, on every connection): for
// protocols other than HTTP to user-supplied hosts (a database to import
// from, a mail server). Timeout bounds the connection; default 10s.
func Dialer(o Options) *net.Dialer {
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	return &net.Dialer{
		Timeout:  o.Timeout,
		Resolver: o.Resolver,
		Control: func(network, address string, _ syscall.RawConn) error {
			if network != "tcp4" && network != "tcp6" {
				return fmt.Errorf("%w: network %s", ErrBlockedAddress, network)
			}
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !o.allowed(ap.Addr()) {
				return fmt.Errorf("%w: %s", ErrBlockedAddress, address)
			}
			return nil
		},
	}
}

// Resolve returns one address of host to pin a connection to, for a
// client that dials by itself (or hands the address to another process).
// Any address of host that is not allowed refuses the host, since another
// lookup could return it (DNS rebinding).
func Resolve(ctx context.Context, host string, o Options) (netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		if !o.allowed(a) {
			return netip.Addr{}, fmt.Errorf("%w: %s", ErrBlockedAddress, host)
		}
		return a.Unmap(), nil
	}
	r := o.Resolver
	if r == nil {
		r = net.DefaultResolver
	}
	addrs, err := r.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return netip.Addr{}, err
	}
	if len(addrs) == 0 {
		return netip.Addr{}, fmt.Errorf("safehttp: %s has no address", host)
	}
	for _, a := range addrs {
		if !o.allowed(a) {
			return netip.Addr{}, fmt.Errorf("%w: %s resolves to %s", ErrBlockedAddress, host, a)
		}
	}
	return addrs[0].Unmap(), nil
}

// schemeGuard refuses non-HTTPS requests unless allowed.
type schemeGuard struct {
	next      http.RoundTripper
	allowHTTP bool
}

func (g *schemeGuard) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" && (r.URL.Scheme != "http" || !g.allowHTTP) {
		return nil, fmt.Errorf("%w: scheme %q", ErrInvalidURL, r.URL.Scheme)
	}
	return g.next.RoundTrip(r)
}

// ValidateURL checks a user-supplied URL before it is stored: https (or
// http when allowed), a host, no user info or fragment, a valid port, no
// control characters, at most 2048 bytes; an IP literal must be allowed and
// "localhost" names are refused. Host names are checked again at dial time.
func ValidateURL(raw string, o Options) (*url.URL, error) {
	bad := func(why string) (*url.URL, error) { return nil, fmt.Errorf("%w: %s", ErrInvalidURL, why) }
	if raw == "" || len(raw) > 2048 {
		return bad("length")
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f {
			return bad("control or space character")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return bad("syntax")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && o.AllowHTTP:
	default:
		return bad("scheme must be https")
	}
	if u.Opaque != "" || u.User != nil || u.Fragment != "" || u.RawFragment != "" {
		return bad("user info, fragment or opaque form")
	}
	host := u.Hostname()
	if host == "" {
		return bad("host")
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return bad("port")
		}
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if a.Zone() != "" || !o.allowed(a) {
			return nil, fmt.Errorf("%w: %s", ErrBlockedAddress, host)
		}
		return u, nil
	}
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	// A host whose last label is a number is an IPv4 address to URL
	// parsers (WHATWG) and to getaddrinfo's inet_aton: 127.1, 0x7f.0.0.1,
	// 0177.0.0.1, 127.000.000.001. Only the canonical form, parsed above,
	// is judged; the others are refused rather than left to the resolver.
	if !o.AllowPrivate && numericLabel(h[strings.LastIndexByte(h, '.')+1:]) {
		return nil, fmt.Errorf("%w: %s (IPv4 in a non-canonical form)", ErrBlockedAddress, host)
	}
	if !o.AllowPrivate && (h == "localhost" || strings.HasSuffix(h, ".localhost") || !strings.Contains(h, ".")) {
		return nil, fmt.Errorf("%w: %s", ErrBlockedAddress, host)
	}
	if strings.ContainsAny(h, "%[]") {
		return bad("host")
	}
	return u, nil
}

// numericLabel reports whether a DNS label is a number in decimal, octal
// (leading 0) or hexadecimal (0x) notation.
func numericLabel(l string) bool {
	if l == "" {
		return false
	}
	if strings.HasPrefix(l, "0x") {
		return strings.Trim(l[2:], "0123456789abcdef") == ""
	}
	return strings.Trim(l, "0123456789") == ""
}

// LookupCheck resolves host and reports ErrBlockedAddress when none of its
// addresses is allowed: an early, friendly check when a URL is saved (the
// dial-time check still decides).
func LookupCheck(ctx context.Context, host string, o Options) error {
	r := o.Resolver
	if r == nil {
		r = net.DefaultResolver
	}
	addrs, err := r.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return err
	}
	for _, a := range addrs {
		if o.allowed(a) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrBlockedAddress, host)
}

// Special-purpose ranges (IANA IPv4/IPv6 special-purpose registries, plus
// NAT64, 6to4 and Teredo, which embed IPv4 addresses).
var blocked = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		// IPv4
		"0.0.0.0/8",       // this network
		"10.0.0.0/8",      // private
		"100.64.0.0/10",   // shared address space (CGNAT)
		"127.0.0.0/8",     // loopback
		"169.254.0.0/16",  // link-local, cloud metadata
		"172.16.0.0/12",   // private
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // documentation
		"192.31.196.0/24", // AS112
		"192.52.193.0/24", // AMT
		"192.88.99.0/24",  // 6to4 relay anycast
		"192.168.0.0/16",  // private
		"192.175.48.0/24", // AS112
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // documentation
		"203.0.113.0/24",  // documentation
		"224.0.0.0/4",     // multicast
		"240.0.0.0/4",     // reserved, broadcast
		// IPv6
		"::/128",          // unspecified
		"::1/128",         // loopback
		"::/96",           // IPv4-compatible (deprecated)
		"::ffff:0:0/96",   // IPv4-mapped (unmapped before the check)
		"::ffff:0:0:0/96", // IPv4-translated
		"64:ff9b::/96",    // NAT64
		"64:ff9b:1::/48",  // local-use NAT64
		"100::/64",        // discard
		"2001::/23",       // IETF protocol assignments (Teredo, ORCHID, …)
		"2001:db8::/32",   // documentation
		"2002::/16",       // 6to4
		"3fff::/20",       // documentation
		"5f00::/16",       // SRv6 SIDs
		"fc00::/7",        // unique local
		"fe80::/10",       // link-local
		"fec0::/10",       // site-local (deprecated)
		"ff00::/8",        // multicast
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// IsPublic reports whether a is a globally routable unicast address: not in
// any special-purpose range. IPv4-mapped IPv6 addresses are judged as IPv4.
func IsPublic(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return false
	}
	a = a.Unmap()
	for _, p := range blocked {
		if p.Contains(a) {
			return false
		}
	}
	return a.Is4() || a.Is6()
}
