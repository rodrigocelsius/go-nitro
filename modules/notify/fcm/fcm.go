// Package fcm pushes to Android, iOS and web apps through Firebase Cloud
// Messaging (HTTP v1), as a notify.PushSender for devices of kind "fcm":
//
//	push, _ := fcm.New(fcm.Config{Credentials: []byte(os.Getenv("FCM_CREDENTIALS"))})
//	n, _ := notify.New(cfg, notify.WithPush(push), …)
//
// Credentials are a service account key (JSON) allowed to send messages.
// The access token is obtained with a JWT signed locally and cached until
// it expires. Tokens FCM no longer knows remove the device.
package fcm

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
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
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

// Kind of the devices this sender serves.
const Kind = "fcm"

const (
	googleTokenURL = "https://oauth2.googleapis.com/token" // #nosec G101 -- the token endpoint URL, not a credential
	scope          = "https://www.googleapis.com/auth/firebase.messaging"
)

// Config of the Firebase project.
type Config struct {
	// Credentials is the service account key JSON.
	Credentials []byte `env:"FCM_CREDENTIALS"`
	// ProjectID defaults to the key's project_id.
	ProjectID string `env:"FCM_PROJECT_ID"`
	// BaseURL and TokenURL override Google's endpoints (tests).
	BaseURL    string
	TokenURL   string
	HTTPClient *http.Client
}

// Sender implements notify.PushSender.
type Sender struct {
	cfg   Config
	email string
	key   *rsa.PrivateKey
	http  *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

var projectRE = regexp.MustCompile(`^[a-z][a-z0-9-]{4,61}[a-z0-9]$`)

// New parses the credentials.
func New(cfg Config) (*Sender, error) {
	var sa struct {
		Type        string `json:"type"`
		ProjectID   string `json:"project_id"`
		PrivateKey  string `json:"private_key"`
		ClientEmail string `json:"client_email"`
	}
	if err := json.Unmarshal(cfg.Credentials, &sa); err != nil || sa.Type != "service_account" {
		return nil, errors.New("fcm: Credentials (FCM_CREDENTIALS) must be a service account key JSON")
	}
	block, _ := pem.Decode([]byte(sa.PrivateKey))
	if block == nil {
		return nil, errors.New("fcm: the service account has no PEM private key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("fcm: private key: %w", err)
	}
	key, ok := k.(*rsa.PrivateKey)
	if !ok || sa.ClientEmail == "" {
		return nil, errors.New("fcm: the service account needs an RSA key and client_email")
	}
	if cfg.ProjectID == "" {
		cfg.ProjectID = sa.ProjectID
	}
	if !projectRE.MatchString(cfg.ProjectID) {
		return nil, errors.New("fcm: invalid project id")
	}
	// The key file's token_uri is ignored: credentials are only ever sent
	// to Google (or to TokenURL, set in code).
	if cfg.TokenURL == "" {
		cfg.TokenURL = googleTokenURL
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://fcm.googleapis.com"
	}
	cfg.BaseURL = strings.TrimSuffix(cfg.BaseURL, "/")
	s := &Sender{cfg: cfg, email: sa.ClientEmail, key: key, http: cfg.HTTPClient}
	if s.http == nil {
		s.http = &http.Client{Timeout: 15 * time.Second}
	}
	return s, nil
}

func (*Sender) Kind() string { return Kind }

var tokenRE = regexp.MustCompile(`^[A-Za-z0-9_:.\-]+$`)

// ValidateToken checks the shape of an FCM registration token.
func (*Sender) ValidateToken(token string) error {
	if len(token) < 20 || len(token) > 4096 || !tokenRE.MatchString(token) {
		return errors.New("not an FCM registration token")
	}
	return nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// assertion is the signed JWT exchanged for an access token.
func (s *Sender) assertion(now time.Time) (string, error) {
	head := b64([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{"iss": s.email, "scope": scope, "aud": s.cfg.TokenURL,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	signing := head + "." + b64(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + b64(sig), nil
}

// accessToken returns a cached token, refreshed a minute before expiry.
func (s *Sender) accessToken(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.token != "" && now.Before(s.expires.Add(-time.Minute)) {
		return s.token, nil
	}
	jwt, err := s.assertion(now)
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {jwt}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("fcm: token: %w", unwrapURL(err))
	}
	defer resp.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &out) != nil || out.AccessToken == "" {
		err := fmt.Errorf("fcm: token: HTTP %d", resp.StatusCode)
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return "", notify.Permanent(err) // bad or revoked credentials
		}
		return "", err
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 3600
	}
	s.token, s.expires = out.AccessToken, now.Add(time.Duration(out.ExpiresIn)*time.Second)
	return s.token, nil
}

func (s *Sender) forget() {
	s.mu.Lock()
	s.token = ""
	s.mu.Unlock()
}

func unwrapURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// Push sends m to one registration token.
func (s *Sender) Push(ctx context.Context, token string, m *notify.Message) error {
	access, err := s.accessToken(ctx)
	if err != nil {
		return err
	}
	data := map[string]string{"notification_id": m.Notification.ID, "type": m.Notification.Type}
	if m.URL != "" {
		data["url"] = m.URL
	}
	msg := map[string]any{"token": token, "notification": map[string]string{"title": m.Title, "body": m.Body}, "data": data}
	if strings.HasPrefix(m.URL, "https://") {
		msg["webpush"] = map[string]any{"fcm_options": map[string]string{"link": m.URL}}
	}
	body, _ := json.Marshal(map[string]any{"message": msg})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.BaseURL+"/v1/projects/"+s.cfg.ProjectID+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return notify.Permanent(err)
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("fcm: %w", unwrapURL(err))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	var apiErr struct {
		Error struct {
			Status  string `json:"status"`
			Message string `json:"message"`
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &apiErr)
	code := apiErr.Error.Status
	for _, d := range apiErr.Error.Details {
		if d.ErrorCode != "" {
			code = d.ErrorCode
		}
	}
	err = fmt.Errorf("fcm: HTTP %d %s", resp.StatusCode, code)
	switch {
	case code == "UNREGISTERED" || code == "SENDER_ID_MISMATCH" || resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%w: %v", notify.ErrDeviceGone, err)
	case code == "INVALID_ARGUMENT" && strings.Contains(strings.ToLower(apiErr.Error.Message), "registration token"):
		return fmt.Errorf("%w: %v", notify.ErrDeviceGone, err)
	case resp.StatusCode == http.StatusUnauthorized:
		s.forget() // a revoked or expired token: the next try fetches one
		return err
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return err
	}
	return notify.Permanent(err)
}
