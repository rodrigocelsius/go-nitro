package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// AccessClaims are the claims of an access token.
type AccessClaims struct {
	jwt.RegisteredClaims
	// SID is the session id: logout and revocation act on it.
	SID string `json:"sid"`
	// AMR lists how the session authenticated (pwd, otp, hwk, …).
	AMR []string `json:"amr,omitempty"`
	// TID is the active tenant, if any.
	TID string `json:"tid,omitempty"`
	// AZV is the account's AuthzVersion when the token was issued.
	AZV   int64    `json:"azv"`
	Email string   `json:"email,omitempty"`
	Roles []string `json:"roles,omitempty"`
	Typ   string   `json:"typ"`
	// ClientID and Scope (space-separated) mark a session delegated to an
	// OAuth client (RFC 9068).
	ClientID string `json:"client_id,omitempty"`
	Scope    string `json:"scope,omitempty"`
}

const accessTyp = "access"

// signer issues access tokens with one key.
type signer struct {
	alg      string
	kid      string
	ed       ed25519.PrivateKey
	hmac     []byte
	issuer   string
	audience string
	// Keys of the previous secrets: they verify, they never sign.
	prevHMAC [][]byte
	prevEd   []ed25519.PublicKey
}

func newSigner(cfg *Config) (*signer, error) {
	s := &signer{alg: cfg.SigningAlg, issuer: cfg.Issuer, audience: cfg.Audience}
	switch cfg.SigningAlg {
	case AlgHS256:
		s.hmac = deriveKey(cfg.Secret, "jwt-hs256", 32)
		s.kid = "hs256"
		for _, p := range cfg.PreviousSecrets {
			s.prevHMAC = append(s.prevHMAC, deriveKey(p, "jwt-hs256", 32))
		}
	default:
		seed := deriveKey(cfg.Secret, "jwt-ed25519", ed25519.SeedSize)
		if cfg.SigningKey != "" {
			b, err := base64.StdEncoding.DecodeString(cfg.SigningKey)
			if err != nil || len(b) != ed25519.SeedSize {
				return nil, errors.New("identity: SigningKey must be a base64 Ed25519 seed of 32 bytes")
			}
			seed = b
		}
		s.ed = ed25519.NewKeyFromSeed(seed)
		s.kid = keyID(s.ed.Public().(ed25519.PublicKey))
		for _, p := range cfg.PreviousSecrets {
			k := ed25519.NewKeyFromSeed(deriveKey(p, "jwt-ed25519", ed25519.SeedSize)).Public().(ed25519.PublicKey)
			if keyID(k) != s.kid {
				s.prevEd = append(s.prevEd, k)
			}
		}
	}
	return s, nil
}

func keyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

func (s *signer) sign(c *AccessClaims) (string, error) {
	c.Issuer = s.issuer
	c.Audience = jwt.ClaimStrings{s.audience}
	c.Typ = accessTyp
	var tok *jwt.Token
	var key any
	if s.alg == AlgHS256 {
		tok, key = jwt.NewWithClaims(jwt.SigningMethodHS256, c), s.hmac
	} else {
		tok, key = jwt.NewWithClaims(jwt.SigningMethodEdDSA, c), s.ed
	}
	tok.Header["kid"] = s.kid
	return tok.SignedString(key)
}

// verifier returns a Verifier for the signer's own tokens.
func (s *signer) verifier() *Verifier {
	v := &Verifier{issuer: s.issuer, audience: s.audience, now: time.Now}
	if s.alg == AlgHS256 {
		v.hmac = hmacKeys(append([][]byte{s.hmac}, s.prevHMAC...))
	} else {
		v.keys = map[string]ed25519.PublicKey{s.kid: s.ed.Public().(ed25519.PublicKey)}
		for _, k := range s.prevEd {
			v.keys[keyID(k)] = k
		}
	}
	return v
}

type jwk struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Use string `json:"use"`
}

type jwkSet struct {
	Keys []jwk `json:"keys"`
}

// jwks is the public key set (empty for HS256).
func (s *signer) jwks() ([]byte, error) {
	set := jwkSet{Keys: []jwk{}}
	if s.ed != nil {
		for _, pub := range append([]ed25519.PublicKey{s.ed.Public().(ed25519.PublicKey)}, s.prevEd...) {
			set.Keys = append(set.Keys, jwk{Kty: "OKP", Crv: "Ed25519", X: base64.RawURLEncoding.EncodeToString(pub), Kid: keyID(pub), Alg: AlgEdDSA, Use: "sig"})
		}
	}
	return json.Marshal(set)
}

// Verifier validates access tokens issued by an Identity, for the issuing app
// and for other services. It implements nitro's TokenProvider, so
// nitro.JWTMiddleware(verifier) protects another service's routes; it cannot
// issue, refresh or revoke tokens. It checks signature, issuer, audience and
// expiry only: it does not see logout until the token expires.
type Verifier struct {
	issuer   string
	audience string
	keys     map[string]ed25519.PublicKey
	hmac     *jwt.VerificationKeySet
	now      func() time.Time
}

func hmacKeys(keys [][]byte) *jwt.VerificationKeySet {
	set := &jwt.VerificationKeySet{}
	for _, k := range keys {
		set.Keys = append(set.Keys, k)
	}
	return set
}

// VerifierConfig configures NewVerifier. Give JWKS for EdDSA, or Secret (the
// issuer's IDENTITY_SECRET) for HS256.
type VerifierConfig struct {
	Issuer   string // default "nitro-identity"
	Audience string // default Issuer
	JWKS     []byte
	Secret   string
	// PreviousSecrets are accepted too (Config.PreviousSecrets, HS256).
	PreviousSecrets []string
	// Now overrides the clock used for expiry checks (tests).
	Now func() time.Time
}

// NewVerifier builds a Verifier from the issuer's JWKS document (EdDSA) or
// master secret (HS256).
func NewVerifier(cfg VerifierConfig) (*Verifier, error) {
	if cfg.Issuer == "" {
		cfg.Issuer = "nitro-identity"
	}
	if cfg.Audience == "" {
		cfg.Audience = cfg.Issuer
	}
	v := &Verifier{issuer: cfg.Issuer, audience: cfg.Audience, now: time.Now}
	if cfg.Now != nil {
		v.now = cfg.Now
	}
	if cfg.Secret != "" {
		if len(cfg.Secret) < 32 {
			return nil, errors.New("identity: verifier Secret must have at least 32 bytes")
		}
		keys := [][]byte{deriveKey(cfg.Secret, "jwt-hs256", 32)}
		for _, p := range cfg.PreviousSecrets {
			if len(p) < 32 {
				return nil, errors.New("identity: verifier PreviousSecrets must have at least 32 bytes each")
			}
			keys = append(keys, deriveKey(p, "jwt-hs256", 32))
		}
		v.hmac = hmacKeys(keys)
	}
	if len(cfg.JWKS) > 0 {
		var set jwkSet
		if err := json.Unmarshal(cfg.JWKS, &set); err != nil {
			return nil, fmt.Errorf("identity: parse JWKS: %w", err)
		}
		v.keys = map[string]ed25519.PublicKey{}
		for _, k := range set.Keys {
			if k.Kty != "OKP" || k.Crv != "Ed25519" {
				continue
			}
			pub, err := base64.RawURLEncoding.DecodeString(k.X)
			if err != nil || len(pub) != ed25519.PublicKeySize {
				return nil, fmt.Errorf("identity: JWKS key %q is not an Ed25519 public key", k.Kid)
			}
			v.keys[k.Kid] = pub
		}
	}
	if len(v.keys) == 0 && v.hmac == nil {
		return nil, errors.New("identity: verifier needs JWKS keys or a Secret")
	}
	return v, nil
}

// FetchJWKS downloads a JWKS document (e.g. https://auth.example.com/.well-known/jwks.json).
func FetchJWKS(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("identity: fetch JWKS: %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

var errBadToken = errors.New("identity: invalid access token")

// Verify parses and validates an access token.
func (v *Verifier) Verify(token string) (*AccessClaims, error) {
	if len(token) > 8192 {
		return nil, errBadToken
	}
	var c AccessClaims
	_, err := jwt.ParseWithClaims(token, &c, func(t *jwt.Token) (any, error) {
		switch t.Method.Alg() {
		case AlgEdDSA:
			kid, _ := t.Header["kid"].(string)
			if k, ok := v.keys[kid]; ok {
				return k, nil
			}
		case AlgHS256:
			if v.hmac != nil {
				return *v.hmac, nil
			}
		}
		return nil, errBadToken
	},
		jwt.WithValidMethods([]string{AlgEdDSA, AlgHS256}),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(v.audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(v.now),
	)
	if err != nil || c.Typ != accessTyp || c.Subject == "" || c.SID == "" {
		return nil, errBadToken
	}
	return &c, nil
}

// ValidateToken implements nitro's TokenProvider.
func (v *Verifier) ValidateToken(_ context.Context, token string) (*domain.Claims, error) {
	c, err := v.Verify(token)
	if err != nil {
		return nil, err
	}
	return c.domainClaims(), nil
}

var errVerifierOnly = errors.New("identity: a Verifier only validates tokens")

func (v *Verifier) GenerateAccessToken(context.Context, *domain.User) (string, error) {
	return "", errVerifierOnly
}

func (v *Verifier) GenerateRefreshToken(context.Context, *domain.User) (string, error) {
	return "", errVerifierOnly
}

func (v *Verifier) RefreshToken(context.Context, string) (*domain.TokenPair, error) {
	return nil, errVerifierOnly
}

func (v *Verifier) RevokeToken(context.Context, string) error { return errVerifierOnly }

func (c *AccessClaims) domainClaims() *domain.Claims {
	return &domain.Claims{UserID: c.Subject, Email: c.Email, Roles: c.Roles, TenantID: c.TID}
}
