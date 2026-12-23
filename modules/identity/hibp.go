package identity

import (
	"bufio"
	"context"
	"crypto/sha1" // #nosec G505 -- the Pwned Passwords range API is keyed by SHA-1 (k-anonymity), not a password store
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ErrBreachCheckUnavailable is returned by a fail-closed HIBP check when the
// service cannot be reached; the policy then refuses the password for now.
var ErrBreachCheckUnavailable = errors.New("identity: breached-password check unavailable")

// HIBPOption configures HIBP.
type HIBPOption func(*hibp)

// HIBPURL replaces the range API base (tests, a mirror or a self-hosted copy).
func HIBPURL(base string) HIBPOption { return func(h *hibp) { h.base = strings.TrimRight(base, "/") } }

// HIBPClient replaces the HTTP client (proxy, transport).
func HIBPClient(c *http.Client) HIBPOption { return func(h *hibp) { h.client = c } }

// HIBPTimeout bounds one lookup. Default 2s.
func HIBPTimeout(d time.Duration) HIBPOption { return func(h *hibp) { h.timeout = d } }

// HIBPMinCount is how many sightings make a password breached. Default 1.
func HIBPMinCount(n int) HIBPOption { return func(h *hibp) { h.min = n } }

// HIBPFailClosed refuses passwords while the service is unreachable. By
// default the check fails open: the other rules still apply.
func HIBPFailClosed() HIBPOption { return func(h *hibp) { h.failClosed = true } }

type hibp struct {
	base       string
	client     *http.Client
	timeout    time.Duration
	min        int
	failClosed bool
}

// HIBP returns a PasswordPolicy.Breached check against the Have I Been Pwned
// range API with k-anonymity: only the first 5 hex characters of the
// password's SHA-1 leave the process, and the response is padded
// (Add-Padding) so its size does not reveal the prefix. Config.HIBP
// (IDENTITY_HIBP=true) turns it on with the defaults.
func HIBP(opts ...HIBPOption) func(ctx context.Context, password string) (bool, error) {
	h := &hibp{base: "https://api.pwnedpasswords.com", client: http.DefaultClient, timeout: 2 * time.Second, min: 1}
	for _, o := range opts {
		o(h)
	}
	return h.check
}

func (h *hibp) check(ctx context.Context, password string) (bool, error) {
	sum := sha1.Sum([]byte(password)) // #nosec G401 -- see the import: only a 5-hex prefix leaves the process
	hash := strings.ToUpper(hex.EncodeToString(sum[:]))
	hit, err := h.lookup(ctx, hash[:5], hash[5:])
	if err != nil && h.failClosed {
		return false, fmt.Errorf("%w: %v", ErrBreachCheckUnavailable, err)
	}
	return hit, err
}

func (h *hibp) lookup(ctx context.Context, prefix, suffix string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.base+"/range/"+prefix, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Add-Padding", "true")
	req.Header.Set("User-Agent", "go-nitro-identity")
	resp, err := h.client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("hibp: status %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 4<<20))
	for sc.Scan() {
		s, n, ok := strings.Cut(strings.TrimSpace(sc.Text()), ":")
		if !ok || !strings.EqualFold(s, suffix) {
			continue
		}
		count, err := strconv.Atoi(n)
		// Padding rows have a count of 0.
		return err == nil && count >= h.min, nil
	}
	return false, sc.Err()
}
