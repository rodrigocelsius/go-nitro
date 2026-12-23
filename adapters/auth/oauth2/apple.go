package oauth2

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// AppleConfig configures Sign in with Apple. The values come from the
// Apple Developer account: Certificates, Identifiers & Profiles.
type AppleConfig struct {
	// ClientID is the Services ID (web) or the bundle id (native apps).
	ClientID string
	// TeamID, KeyID and PrivateKey (the .p8 file, PEM) sign the client
	// secret (an ES256 JWT, made fresh for each token exchange).
	TeamID     string
	KeyID      string
	PrivateKey string
	// RedirectURL is {API}{prefix}/oauth/apple/callback, registered as a
	// Return URL of the Services ID (HTTPS only).
	RedirectURL string
	// Scopes default to name and email.
	Scopes []string
	// Endpoints override appleid.apple.com (tests).
	Endpoints domain.OAuthEndpoints
}

// AppleProvider is Sign in with Apple: the authorization code flow with
// response_mode=form_post (Apple POSTs the callback when name or email
// are asked for), an ES256 client secret, and the user taken from the ID
// token, checked against Apple's JWKS, the client id, the expiry and the
// issuer https://appleid.apple.com. Apple verifies every address it
// returns, private relay ones (…@privaterelay.appleid.com) included.
type AppleProvider struct {
	cfg      AppleConfig
	key      *ecdsa.PrivateKey
	verifier *idTokenVerifier
	client   *http.Client
	now      func() time.Time
}

const appleIssuer = "https://appleid.apple.com"

// Apple returns the Sign in with Apple provider; it fails on a missing
// setting or a private key that is not a P-256 PKCS #8 key.
func Apple(cfg AppleConfig) (*AppleProvider, error) {
	if cfg.ClientID == "" || cfg.TeamID == "" || cfg.KeyID == "" || cfg.RedirectURL == "" {
		return nil, errors.New("oauth2 apple: ClientID, TeamID, KeyID and RedirectURL are required")
	}
	block, _ := pem.Decode([]byte(cfg.PrivateKey))
	if block == nil {
		return nil, errors.New("oauth2 apple: PrivateKey is not PEM (the .p8 file)")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("oauth2 apple: PrivateKey: %w", err)
	}
	key, ok := k.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("oauth2 apple: PrivateKey must be a P-256 (ES256) key")
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"name", "email"}
	}
	e := &cfg.Endpoints
	if e.AuthURL == "" {
		e.AuthURL = appleIssuer + "/auth/authorize"
	}
	if e.TokenURL == "" {
		e.TokenURL = appleIssuer + "/auth/token"
	}
	if e.JWKSURL == "" {
		e.JWKSURL = appleIssuer + "/auth/keys"
	}
	return &AppleProvider{cfg: cfg, key: key, verifier: newIDTokenVerifier(e.JWKSURL),
		client: &http.Client{Timeout: 10 * time.Second}, now: time.Now}, nil
}

// Name implements OAuthProvider.
func (p *AppleProvider) Name() string { return "apple" }

// FormPost tells identity that the callback arrives as a cross-site POST:
// it serves POST {prefix}/oauth/apple/callback and sends the state cookie
// with SameSite=None.
func (p *AppleProvider) FormPost() bool { return true }

// AuthURL implements OAuthProvider.
func (p *AppleProvider) AuthURL(state string) string {
	q := url.Values{
		"response_type": {"code"},
		"response_mode": {"form_post"},
		"client_id":     {p.cfg.ClientID},
		"redirect_uri":  {p.cfg.RedirectURL},
		"scope":         {strings.Join(p.cfg.Scopes, " ")},
		"state":         {state},
	}
	sep := "?"
	if strings.Contains(p.cfg.Endpoints.AuthURL, "?") {
		sep = "&"
	}
	return p.cfg.Endpoints.AuthURL + sep + q.Encode()
}

// Callback implements OAuthProvider: it exchanges code and reads the ID
// token.
func (p *AppleProvider) Callback(ctx context.Context, code string) (*domain.User, error) {
	secret, err := p.clientSecret()
	if err != nil {
		return nil, err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {p.cfg.RedirectURL},
		"client_id":     {p.cfg.ClientID},
		"client_secret": {secret},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.Endpoints.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oauth2 apple: exchange: %w", err)
	}
	defer resp.Body.Close()
	var tok struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&tok); err != nil {
		return nil, fmt.Errorf("oauth2 apple: exchange: status %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || tok.Error != "" {
		return nil, fmt.Errorf("oauth2 apple: exchange: status %d %s", resp.StatusCode, tok.Error)
	}
	c, err := p.verifier.verify(ctx, tok.IDToken, p.cfg.ClientID, func(c *idClaims) bool { return c.Iss == appleIssuer })
	if err != nil {
		return nil, fmt.Errorf("oauth2 apple: %w", err)
	}
	return &domain.User{ID: c.Sub, Email: c.Email, EmailVerified: c.Email != "" && bool(c.EmailVerified)}, nil
}

// clientSecret is the ES256 JWT Apple takes as client_secret, valid five
// minutes.
func (p *AppleProvider) clientSecret() (string, error) {
	now := p.now()
	seg := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	signing := seg(map[string]string{"alg": "ES256", "kid": p.cfg.KeyID}) + "." + seg(map[string]any{
		"iss": p.cfg.TeamID, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"aud": appleIssuer, "sub": p.cfg.ClientID,
	})
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, p.key, sum[:])
	if err != nil {
		return "", fmt.Errorf("oauth2 apple: sign client secret: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
