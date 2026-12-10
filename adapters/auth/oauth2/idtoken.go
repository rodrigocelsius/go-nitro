package oauth2

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// idTokenVerifier checks OIDC ID tokens: an RS256 signature by a key of the
// provider's JWKS (fetched and cached; refetched at most once a minute for
// an unknown kid), the audience, the expiry and the issuer. The token comes
// straight from the token endpoint over TLS, so this is defense in depth: a
// wrong TokenURL or a tampered response still yields no user.
type idTokenVerifier struct {
	jwksURL string
	client  *http.Client
	now     func() time.Time

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time
}

const (
	maxIDToken   = 16 << 10
	maxJWKS      = 1 << 20
	clockSkew    = time.Minute
	jwksMinFetch = time.Minute
)

var errIDToken = errors.New("invalid id_token")

func newIDTokenVerifier(jwksURL string) *idTokenVerifier {
	return &idTokenVerifier{jwksURL: jwksURL, client: &http.Client{Timeout: 10 * time.Second}, now: time.Now}
}

// idClaims are the claims the providers here read. Booleans arrive as JSON
// booleans or as the strings "true"/"false" (Apple).
type idClaims struct {
	Iss           string   `json:"iss"`
	Sub           string   `json:"sub"`
	Aud           audience `json:"aud"`
	Exp           int64    `json:"exp"`
	Iat           int64    `json:"iat"`
	Email         string   `json:"email"`
	EmailVerified flexBool `json:"email_verified"`
	Name          string   `json:"name"`
	TID           string   `json:"tid"`
	XmsEdov       flexBool `json:"xms_edov"`
}

type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = []string{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

type flexBool bool

func (f *flexBool) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case "true", `"true"`:
		*f = true
	case "false", `"false"`, "null":
		*f = false
	default:
		return errors.New("not a boolean")
	}
	return nil
}

// verify checks raw for clientID and returns its claims; issuerOK decides
// on the iss claim (it may depend on other claims, as Microsoft's tid).
func (v *idTokenVerifier) verify(ctx context.Context, raw, clientID string, issuerOK func(*idClaims) bool) (*idClaims, error) {
	if raw == "" || len(raw) > maxIDToken {
		return nil, errIDToken
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, errIDToken
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodeSegment(parts[0], &hdr); err != nil || hdr.Alg != "RS256" || hdr.Kid == "" {
		return nil, errIDToken
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errIDToken
	}
	key, err := v.key(ctx, hdr.Kid)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
		return nil, errIDToken
	}
	var c idClaims
	if err := decodeSegment(parts[1], &c); err != nil {
		return nil, errIDToken
	}
	now := v.now()
	okAud := false
	for _, a := range c.Aud {
		okAud = okAud || a == clientID
	}
	switch {
	case !okAud, c.Sub == "", len(c.Sub) > 255,
		c.Exp == 0, now.After(time.Unix(c.Exp, 0).Add(clockSkew)),
		c.Iat != 0 && time.Unix(c.Iat, 0).After(now.Add(clockSkew)),
		!issuerOK(&c):
		return nil, errIDToken
	}
	return &c, nil
}

func decodeSegment(s string, dest any) error {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dest)
}

// key returns the JWKS key kid, fetching the set when it is unknown.
func (v *idTokenVerifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	if !v.fetched.IsZero() && v.now().Sub(v.fetched) < jwksMinFetch {
		return nil, errIDToken
	}
	keys, err := v.fetch(ctx)
	v.fetched = v.now()
	if err != nil {
		return nil, fmt.Errorf("jwks: %w", err)
	}
	v.keys = keys
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, errIDToken
}

func (v *idTokenVerifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kty, Kid, Use, Alg, N, E string
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJWKS)).Decode(&set); err != nil {
		return nil, err
	}
	out := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || k.Kid == "" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "RS256") {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if pub.N.BitLen() < 2048 || pub.E < 3 {
			continue
		}
		out[k.Kid] = pub
	}
	if len(out) == 0 {
		return nil, errors.New("no usable RSA keys")
	}
	return out, nil
}
