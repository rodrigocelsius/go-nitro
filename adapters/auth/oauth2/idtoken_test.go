package oauth2

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

var rsaKey, otherKey = mustRSA(), mustRSA()

func mustRSA() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// signRS256 makes an ID token; hdr overrides the header.
func signRS256(key *rsa.PrivateKey, hdr map[string]any, claims map[string]any) string {
	if hdr == nil {
		hdr = map[string]any{"alg": "RS256", "kid": "k1"}
	}
	h, _ := json.Marshal(hdr)
	c, _ := json.Marshal(claims)
	signing := b64(h) + "." + b64(c)
	sum := sha256.Sum256([]byte(signing))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	return signing + "." + b64(sig)
}

// oidcServer serves a JWKS with rsaKey as "k1" and a token endpoint that
// answers idToken() for the code "good".
type oidcServer struct {
	*httptest.Server
	idToken    func() string
	jwksHits   atomic.Int32
	lastForm   url.Values
	tokenCalls atomic.Int32
}

func newOIDCServer(t *testing.T) *oidcServer {
	t.Helper()
	s := &oidcServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		s.jwksHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256", "n": b64(rsaKey.N.Bytes()), "e": b64(big.NewInt(int64(rsaKey.E)).Bytes())},
			{"kty": "EC", "kid": "ec"}, // ignored
		}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		s.tokenCalls.Add(1)
		_ = r.ParseForm()
		s.lastForm = r.PostForm
		if r.PostForm.Get("code") != "good" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": s.idToken()})
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func msClaims(srvURL, tid string) map[string]any {
	now := time.Now()
	return map[string]any{"iss": srvURL + "/" + tid + "/v2.0", "aud": "client-1", "sub": "sub-1", "tid": tid,
		"email": "ana@example.com", "name": "Ana", "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()}
}

func microsoftFor(s *oidcServer) *Provider {
	return Microsoft(domain.OAuthConfig{ClientID: "client-1", ClientSecret: "secret", RedirectURL: "https://api/cb",
		Endpoints: domain.OAuthEndpoints{AuthURL: s.URL + "/authorize", TokenURL: s.URL + "/token", JWKSURL: s.URL + "/keys"}})
}

func TestMicrosoft(t *testing.T) {
	s := newOIDCServer(t)
	p := microsoftFor(s)
	if p.Name() != "microsoft" || !strings.Contains(p.AuthURLPKCE("st", "verifier-verifier-verifier-verifier-1234"), "code_challenge_method=S256") {
		t.Fatal("defaults")
	}
	work := "72f988bf-86f1-41af-91ab-2d7cd011db47"
	cases := []struct {
		name     string
		claims   func() map[string]any
		verified bool
	}{
		{"personal account", func() map[string]any { return msClaims(s.URL, microsoftConsumers) }, true},
		{"work account", func() map[string]any { return msClaims(s.URL, work) }, false},
		{"work account, domain owner verified", func() map[string]any {
			c := msClaims(s.URL, work)
			c["xms_edov"] = true
			return c
		}, true},
		{"audience list", func() map[string]any {
			c := msClaims(s.URL, microsoftConsumers)
			c["aud"] = []string{"other", "client-1"}
			return c
		}, true},
	}
	for _, tc := range cases {
		s.idToken = func() string { return signRS256(rsaKey, nil, tc.claims()) }
		u, err := p.CallbackPKCE(context.Background(), "good", "verifier-verifier-verifier-verifier-1234")
		if err != nil || u.ID != "sub-1" || u.Email != "ana@example.com" || u.Name != "Ana" || u.EmailVerified != tc.verified {
			t.Fatalf("%s: %+v %v", tc.name, u, err)
		}
	}
	if s.lastForm.Get("code_verifier") == "" {
		t.Fatal("PKCE verifier not sent")
	}
	if s.jwksHits.Load() != 1 {
		t.Fatalf("JWKS fetched %d times, want once (cached)", s.jwksHits.Load())
	}
}

// TestIDTokenAttacks: every way of bending the ID token yields no user.
func TestIDTokenAttacks(t *testing.T) {
	s := newOIDCServer(t)
	p := microsoftFor(s)
	good := func() map[string]any { return msClaims(s.URL, microsoftConsumers) }
	with := func(k string, v any) func() string {
		return func() string {
			c := good()
			if v == nil {
				delete(c, k)
			} else {
				c[k] = v
			}
			return signRS256(rsaKey, nil, c)
		}
	}
	tampered := func() string {
		tok := signRS256(rsaKey, nil, good())
		parts := strings.Split(tok, ".")
		c := good()
		c["sub"] = "admin"
		cb, _ := json.Marshal(c)
		return parts[0] + "." + b64(cb) + "." + parts[2]
	}
	attacks := map[string]func() string{
		"no token":  func() string { return "" },
		"garbage":   func() string { return "a.b.c" },
		"two parts": func() string { return "e30.e30" },
		"alg none": func() string {
			h, _ := json.Marshal(map[string]string{"alg": "none"})
			c, _ := json.Marshal(good())
			return b64(h) + "." + b64(c) + "."
		},
		"alg HS256":            func() string { return signRS256(rsaKey, map[string]any{"alg": "HS256", "kid": "k1"}, good()) },
		"no kid":               func() string { return signRS256(rsaKey, map[string]any{"alg": "RS256"}, good()) },
		"unknown kid":          func() string { return signRS256(rsaKey, map[string]any{"alg": "RS256", "kid": "zz"}, good()) },
		"another key":          func() string { return signRS256(otherKey, nil, good()) },
		"tampered claims":      tampered,
		"wrong audience":       with("aud", "someone-else"),
		"no audience":          with("aud", nil),
		"expired":              with("exp", time.Now().Add(-time.Hour).Unix()),
		"no expiry":            with("exp", nil),
		"issued in the future": with("iat", time.Now().Add(time.Hour).Unix()),
		"wrong issuer":         with("iss", "https://evil.example/"+microsoftConsumers+"/v2.0"),
		"issuer of other tid":  with("iss", s.URL+"/72f988bf-86f1-41af-91ab-2d7cd011db47/v2.0"),
		"no tid":               with("tid", nil),
		"no subject":           with("sub", nil),
		"huge subject":         with("sub", strings.Repeat("x", 300)),
		"no email":             with("email", nil),
		"bad bool":             with("xms_edov", "yes"),
		"oversized":            func() string { return strings.Repeat("a", maxIDToken+1) },
	}
	for name, mk := range attacks {
		s.idToken = mk
		if u, err := p.CallbackPKCE(context.Background(), "good", "verifier-verifier-verifier-verifier-1234"); err == nil {
			t.Errorf("%s: accepted %+v", name, u)
		}
	}
	// Unknown kids refetch the JWKS at most once a minute.
	if n := s.jwksHits.Load(); n > 2 {
		t.Errorf("JWKS fetched %d times by the attacks", n)
	}
}

func applePEM(t *testing.T) (string, *ecdsa.PrivateKey) {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), k
}

func TestApple(t *testing.T) {
	s := newOIDCServer(t)
	keyPEM, key := applePEM(t)
	cfg := AppleConfig{ClientID: "com.example.web", TeamID: "TEAM123", KeyID: "KEY123", PrivateKey: keyPEM,
		RedirectURL: "https://api.example.com/auth/oauth/apple/callback",
		Endpoints:   domain.OAuthEndpoints{AuthURL: s.URL + "/authorize", TokenURL: s.URL + "/token", JWKSURL: s.URL + "/keys"}}
	p, err := Apple(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !p.FormPost() || p.Name() != "apple" {
		t.Fatal("form post / name")
	}
	au, _ := url.Parse(p.AuthURL("state-1"))
	if q := au.Query(); q.Get("response_mode") != "form_post" || q.Get("scope") != "name email" || q.Get("state") != "state-1" ||
		q.Get("client_id") != "com.example.web" || q.Get("redirect_uri") != cfg.RedirectURL {
		t.Fatalf("auth url %s", au)
	}
	claims := func() map[string]any {
		now := time.Now()
		return map[string]any{"iss": appleIssuer, "aud": "com.example.web", "sub": "000123.abc", "email": "x1@privaterelay.appleid.com",
			"email_verified": "true", "is_private_email": "true", "iat": now.Unix(), "exp": now.Add(10 * time.Minute).Unix()}
	}
	s.idToken = func() string { return signRS256(rsaKey, nil, claims()) }
	u, err := p.Callback(context.Background(), "good")
	if err != nil || u.ID != "000123.abc" || u.Email != "x1@privaterelay.appleid.com" || !u.EmailVerified {
		t.Fatalf("user %+v %v", u, err)
	}
	// The client secret is an ES256 JWT of the team, for the Services ID.
	secret := s.lastForm.Get("client_secret")
	parts := strings.Split(secret, ".")
	if len(parts) != 3 {
		t.Fatalf("client secret %q", secret)
	}
	var hdr, cl map[string]any
	_ = decodeSegment(parts[0], &hdr)
	_ = decodeSegment(parts[1], &cl)
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if hdr["alg"] != "ES256" || hdr["kid"] != "KEY123" || cl["iss"] != "TEAM123" || cl["sub"] != "com.example.web" || cl["aud"] != appleIssuer ||
		len(sig) != 64 || !ecdsa.Verify(&key.PublicKey, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatalf("client secret %v %v", hdr, cl)
	}
	if exp, iat := cl["exp"].(float64), cl["iat"].(float64); exp-iat > 600 {
		t.Fatalf("client secret lives %vs", exp-iat)
	}
	// Apple's issuer only; a false email_verified is kept false.
	for name, edit := range map[string]func(map[string]any){
		"wrong issuer":    func(c map[string]any) { c["iss"] = "https://login.microsoftonline.com" },
		"other client id": func(c map[string]any) { c["aud"] = "com.example.other" },
	} {
		s.idToken = func() string { c := claims(); edit(c); return signRS256(rsaKey, nil, c) }
		if _, err := p.Callback(context.Background(), "good"); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	s.idToken = func() string { c := claims(); c["email_verified"] = false; return signRS256(rsaKey, nil, c) }
	if u, err := p.Callback(context.Background(), "good"); err != nil || u.EmailVerified {
		t.Fatalf("unverified %+v %v", u, err)
	}
	if _, err := p.Callback(context.Background(), "bad"); err == nil {
		t.Fatal("bad code accepted")
	}
}

func TestAppleConfig(t *testing.T) {
	keyPEM, _ := applePEM(t)
	rsaDER, _ := x509.MarshalPKCS8PrivateKey(rsaKey)
	rsaPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rsaDER}))
	base := AppleConfig{ClientID: "c", TeamID: "t", KeyID: "k", PrivateKey: keyPEM, RedirectURL: "https://x/cb"}
	for name, edit := range map[string]func(*AppleConfig){
		"no client id": func(c *AppleConfig) { c.ClientID = "" },
		"no team":      func(c *AppleConfig) { c.TeamID = "" },
		"not PEM":      func(c *AppleConfig) { c.PrivateKey = "nope" },
		"RSA key":      func(c *AppleConfig) { c.PrivateKey = rsaPEM },
	} {
		c := base
		edit(&c)
		if _, err := Apple(c); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := Apple(base); err != nil {
		t.Fatal(err)
	}
}

// FuzzIDToken: any token string is refused or verified, never a panic.
func FuzzIDToken(f *testing.F) {
	f.Add(signRS256(rsaKey, nil, map[string]any{"aud": "c", "sub": "s", "exp": 9999999999, "iss": "i"}))
	f.Add("e30.e30.")
	f.Add("..")
	v := &idTokenVerifier{now: time.Now, keys: map[string]*rsa.PublicKey{"k1": &rsaKey.PublicKey}, fetched: time.Now().Add(time.Hour)}
	f.Fuzz(func(t *testing.T, raw string) {
		c, err := v.verify(context.Background(), raw, "c", func(*idClaims) bool { return true })
		if err == nil && (c.Sub == "" || len(c.Sub) > 255) {
			t.Fatalf("accepted %+v", c)
		}
	})
}
