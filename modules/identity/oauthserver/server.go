// Package oauthserver makes an identity app an OAuth 2.1 authorization
// server for third-party clients (AI agents, editors, integrations) and a
// device authorization server (RFC 8628) for its own CLI:
//
//	id, _ := identity.New(cfg, identity.WithAuthorizer(az), identity.WithOrganizations("owner"),
//		identity.WithScopes(map[string]identity.Scope{
//			"read":  {Role: "reader", Requires: "posts.read", Description: "Read your posts"},
//			"write": {Role: "writer", Requires: "posts.write", Description: "Change your posts"},
//		}))
//	srv, _ := oauthserver.New(id, oauthserver.Config{Issuer: "https://api.example.com"},
//		oauthserver.WithClients(oauthserver.Client{ID: "example-cli", Name: "Example CLI", FirstParty: true}))
//	srv.Mount(app, "/oauth")
//
// Clients register themselves (RFC 7591) as public clients and use the
// authorization code flow with PKCE S256 only; the person picks one
// organization and approves the scopes on the app's consent page. A grant
// is an identity session delegated to the client (identity.IssueSession):
// access tokens are identity's JWTs (with client_id and scope), refresh
// tokens rotate with reuse detection, revocation (RFC 7009) and the
// person's grant list are its sessions. A delegated session acts with the
// scopes' roles only while the person may still grant them.
//
// First-party clients (Config: WithClients) get the person's own session
// instead: the app's CLI through the device flow.
package oauthserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
)

// Config of the server; zero values take the defaults shown.
type Config struct {
	// Issuer is the server's public base URL, published in the metadata
	// (RFC 8414). Required.
	Issuer string `env:"OAUTH_ISSUER"`
	// ConsentPath is the app page that asks the person to approve a client
	// (identity's AppURL + it). Default /oauth/consent.
	ConsentPath string `env:"OAUTH_CONSENT_PATH"`
	// DevicePath is the app page where the person types a user code.
	// Default /device.
	DevicePath string `env:"OAUTH_DEVICE_PATH"`
	// DefaultScopes apply when a client asks for none. Default: the first
	// declared scope in alphabetical order.
	DefaultScopes []string `env:"OAUTH_DEFAULT_SCOPES"`
	// CodeTTL bounds authorization codes. Default 10m.
	CodeTTL time.Duration `env:"OAUTH_CODE_TTL"`
	// DeviceTTL bounds device codes; DeviceInterval is the polling interval.
	// Defaults 10m and 5s.
	DeviceTTL      time.Duration `env:"OAUTH_DEVICE_TTL"`
	DeviceInterval time.Duration `env:"OAUTH_DEVICE_INTERVAL"`
	// GrantIdle and GrantAbsolute bound a grant (its session): unused for
	// GrantIdle it ends; it never outlives GrantAbsolute. Defaults 30 days
	// and 365 days.
	GrantIdle     time.Duration `env:"OAUTH_GRANT_IDLE"`
	GrantAbsolute time.Duration `env:"OAUTH_GRANT_ABSOLUTE"`
	// DisableRegistration turns dynamic client registration off.
	DisableRegistration bool `env:"OAUTH_DISABLE_REGISTRATION"`
	// RegistrationsPerHour caps registrations from one IP (default 20) and
	// MaxRegistrationsPerHour from everyone (default 1000).
	RegistrationsPerHour    int `env:"OAUTH_REGISTRATIONS_PER_HOUR"`
	MaxRegistrationsPerHour int `env:"OAUTH_MAX_REGISTRATIONS_PER_HOUR"`
}

func (c *Config) defaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	if c.ConsentPath == "" {
		c.ConsentPath = "/oauth/consent"
	}
	if c.DevicePath == "" {
		c.DevicePath = "/device"
	}
	def(&c.CodeTTL, 10*time.Minute)
	def(&c.DeviceTTL, 10*time.Minute)
	def(&c.DeviceInterval, 5*time.Second)
	def(&c.GrantIdle, 30*24*time.Hour)
	def(&c.GrantAbsolute, 365*24*time.Hour)
	if c.RegistrationsPerHour <= 0 {
		c.RegistrationsPerHour = 20
	}
	if c.MaxRegistrationsPerHour <= 0 {
		c.MaxRegistrationsPerHour = 1000
	}
}

// Server is the authorization server. Build it with New.
type Server struct {
	id       *identity.Identity
	cfg      Config
	store    Store
	static   map[string]*Client
	appURL   string
	orgsOn   bool
	scopes   map[string]identity.Scope
	defaults []string
}

// Option customizes New.
type Option func(*Server)

// WithStore sets the Store (default NewMemoryStore()).
func WithStore(s Store) Option { return func(sv *Server) { sv.store = s } }

// WithClients declares clients in code (first-party ones in particular).
// Their redirect URIs follow the same rules as registered ones; a device
// flow client needs none.
func WithClients(cs ...Client) Option {
	return func(sv *Server) {
		for _, c := range cs {
			c := c
			sv.static[c.ID] = c.clone()
		}
	}
}

// New builds the server over id.
func New(id *identity.Identity, cfg Config, opts ...Option) (*Server, error) {
	cfg.defaults()
	if !strings.HasPrefix(cfg.Issuer, "https://") && !strings.HasPrefix(cfg.Issuer, "http://") {
		return nil, errors.New("oauthserver: Config.Issuer must be the server's http(s) base URL")
	}
	cfg.Issuer = strings.TrimRight(cfg.Issuer, "/")
	s := &Server{id: id, cfg: cfg, static: map[string]*Client{}, appURL: strings.TrimRight(id.Config().AppURL, "/"), scopes: id.Scopes()}
	for _, o := range opts {
		o(s)
	}
	if s.store == nil {
		s.store = NewMemoryStore()
	}
	s.orgsOn = id.OrganizationsEnabled()
	for cid, c := range s.static {
		if cid == "" || len(cid) > 128 {
			return nil, errors.New("oauthserver: client id is 1 to 128 characters")
		}
		for _, u := range c.RedirectURIs {
			if !validateRedirect(u) {
				return nil, errors.New("oauthserver: invalid redirect URI for client " + cid)
			}
		}
	}
	thirdParty := !cfg.DisableRegistration
	for _, c := range s.static {
		if !c.FirstParty {
			thirdParty = true
		}
	}
	if thirdParty {
		if len(s.scopes) == 0 {
			return nil, errors.New("oauthserver: third-party clients need identity.WithScopes")
		}
		if !s.orgsOn {
			return nil, errors.New("oauthserver: third-party clients need identity.WithOrganizations")
		}
	}
	s.defaults = cfg.DefaultScopes
	if len(s.defaults) == 0 && len(s.scopes) > 0 {
		names := make([]string, 0, len(s.scopes))
		for n := range s.scopes {
			names = append(names, n)
		}
		slices.Sort(names)
		s.defaults = names[:1]
	}
	for _, d := range s.defaults {
		if _, ok := s.scopes[d]; !ok {
			return nil, errors.New("oauthserver: default scope " + d + " is not declared")
		}
	}
	return s, nil
}

// Error is an OAuth error (RFC 6749 §5.2): rendered {"error", "error_description"}.
type Error struct {
	Status      int
	Code        string
	Description string
}

func (e *Error) Error() string   { return e.Code + ": " + e.Description }
func (e *Error) StatusCode() int { return e.Status }
func (e *Error) Body() any {
	return map[string]string{"error": e.Code, "error_description": e.Description}
}

// Is matches by Code.
func (e *Error) Is(target error) bool {
	var t *Error
	return errors.As(target, &t) && t.Code == e.Code
}

func oerr(status int, code, desc string) *Error {
	return &Error{Status: status, Code: code, Description: desc}
}

// OAuth errors.
var (
	ErrInvalidRequest  = oerr(http.StatusBadRequest, "invalid_request", "the request is missing or has an invalid parameter")
	ErrInvalidClient   = oerr(http.StatusUnauthorized, "invalid_client", "unknown client")
	ErrInvalidGrant    = oerr(http.StatusBadRequest, "invalid_grant", "the code or token is invalid, expired, used or for another client")
	ErrInvalidScope    = oerr(http.StatusBadRequest, "invalid_scope", "unknown scope, or one you may not grant")
	ErrUnsupportedType = oerr(http.StatusBadRequest, "unsupported_grant_type", "unsupported grant type")
	ErrInvalidRedirect = oerr(http.StatusBadRequest, "invalid_redirect_uri", "the redirect URI is not registered for this client")
	ErrPending         = oerr(http.StatusBadRequest, "authorization_pending", "the person has not answered yet")
	ErrSlowDown        = oerr(http.StatusBadRequest, "slow_down", "poll less often")
	ErrExpired         = oerr(http.StatusBadRequest, "expired_token", "the device code expired or was used")
	ErrAccessDenied    = oerr(http.StatusBadRequest, "access_denied", "the person refused")
	ErrRegistration    = oerr(http.StatusForbidden, "registration_disabled", "dynamic client registration is off")
	ErrTooMany         = oerr(http.StatusTooManyRequests, "too_many_requests", "too many registrations; try again later")
	ErrUnknownUserCode = oerr(http.StatusNotFound, "invalid_user_code", "unknown or expired code")
	ErrNotAllowed      = oerr(http.StatusForbidden, "session_required", "approve with a signed-in account")
)

// client finds a declared or registered client.
func (s *Server) client(ctx context.Context, id string) (*Client, error) {
	if id == "" || len(id) > 128 {
		return nil, ErrInvalidClient
	}
	if c, ok := s.static[id]; ok {
		return c.clone(), nil
	}
	c, err := s.store.ClientByID(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrInvalidClient
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Register registers a public client (RFC 7591). ip throttles abuse.
func (s *Server) Register(ctx context.Context, name string, redirectURIs []string, ip string) (*Client, error) {
	if s.cfg.DisableRegistration {
		return nil, ErrRegistration
	}
	name = clip(name, maxName)
	if name == "" {
		name = "OAuth client"
	}
	if len(redirectURIs) == 0 || len(redirectURIs) > maxRedirects {
		return nil, ErrInvalidRedirect
	}
	uris := []string{}
	for _, u := range redirectURIs {
		if !validateRedirect(u) {
			return nil, ErrInvalidRedirect
		}
		if !slices.Contains(uris, u) {
			uris = append(uris, u)
		}
	}
	if ok, _, err := s.id.Limiter().Allow(ctx, "oauth_register:"+ip, s.cfg.RegistrationsPerHour, time.Hour); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrTooMany
	}
	now := s.id.Now()
	if n, err := s.store.CountClientsSince(ctx, now.Add(-time.Hour)); err != nil {
		return nil, err
	} else if n >= s.cfg.MaxRegistrationsPerHour {
		return nil, ErrTooMany
	}
	c := &Client{ID: "c_" + strings.ReplaceAll(nitrouuid.NewString(), "-", ""), Name: name, RedirectURIs: uris, CreatedAt: now}
	if err := s.store.CreateClient(ctx, c); err != nil {
		return nil, err
	}
	return c, nil
}

// scopesOf parses and checks a requested scope string.
func (s *Server) scopesOf(raw string) ([]string, error) {
	sc := identity.NormalizeScopes(raw)
	if len(sc) == 0 {
		sc = slices.Clone(s.defaults)
	}
	if len(sc) > 32 {
		return nil, ErrInvalidScope
	}
	for _, x := range sc {
		if _, ok := s.scopes[x]; !ok {
			return nil, ErrInvalidScope
		}
	}
	return sc, nil
}

// AuthorizeRequest is the authorization request of RFC 6749 §4.1.1 with
// PKCE (RFC 7636).
type AuthorizeRequest struct {
	ResponseType        string
	ClientID            string
	RedirectURI         string
	Scope               string
	State               string
	CodeChallenge       string
	CodeChallengeMethod string
}

// CheckAuthorize validates a request before the consent page shows it. An
// unknown client or redirect URI must not be redirected to (render the
// error); other errors go back to the client (ErrorRedirect).
func (s *Server) CheckAuthorize(ctx context.Context, r AuthorizeRequest) (*Client, []string, error) {
	c, err := s.client(ctx, r.ClientID)
	if err != nil {
		return nil, nil, err
	}
	if !redirectAllowed(c, r.RedirectURI) {
		return nil, nil, ErrInvalidRedirect
	}
	if r.ResponseType != "" && r.ResponseType != "code" {
		return c, nil, oerr(http.StatusBadRequest, "unsupported_response_type", "only response_type=code")
	}
	if !validChallenge(r.CodeChallenge, r.CodeChallengeMethod) {
		return c, nil, oerr(http.StatusBadRequest, "invalid_request", "PKCE with code_challenge_method=S256 is required")
	}
	if len(r.State) > 1024 {
		return c, nil, ErrInvalidRequest
	}
	if c.FirstParty {
		return c, nil, nil
	}
	sc, err := s.scopesOf(r.Scope)
	if err != nil {
		return c, nil, err
	}
	return c, sc, nil
}

// ErrorRedirect is where to send the browser for an error of a request
// whose client and redirect URI are valid.
func ErrorRedirect(redirectURI, state string, err error) string {
	var e *Error
	if !errors.As(err, &e) {
		e = oerr(http.StatusInternalServerError, "server_error", "")
	}
	return withQuery(redirectURI, map[string]string{"error": e.Code, "error_description": e.Description, "state": state})
}

// ScopeInfo describes a scope on a consent page.
type ScopeInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// TenantChoice is an organization the person may pick, with the scopes
// they may grant there.
type TenantChoice struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Slug      string   `json:"slug,omitempty"`
	Grantable []string `json:"grantable"`
}

// Consent is what a consent page shows.
type Consent struct {
	Client     *Client        `json:"client"`
	FirstParty bool           `json:"first_party"`
	Scopes     []ScopeInfo    `json:"scopes"`
	Tenants    []TenantChoice `json:"tenants"`
}

func person(p *identity.Principal) error {
	if p == nil {
		return identity.ErrUnauthenticated
	}
	if p.Kind == identity.KindAPIKey || p.ClientID != "" || p.AccountID == "" {
		return ErrNotAllowed
	}
	return nil
}

func (s *Server) consent(ctx context.Context, p *identity.Principal, c *Client, scopes []string) (*Consent, error) {
	out := &Consent{Client: c, FirstParty: c.FirstParty, Scopes: []ScopeInfo{}, Tenants: []TenantChoice{}}
	for _, x := range scopes {
		out.Scopes = append(out.Scopes, ScopeInfo{Name: x, Description: s.scopes[x].Description})
	}
	if c.FirstParty {
		return out, nil
	}
	orgs, err := s.id.Orgs(ctx, p)
	if err != nil {
		return nil, err
	}
	for _, o := range orgs {
		g, err := s.id.GrantableScopes(ctx, p.AccountID, o.ID, scopes)
		if err != nil {
			return nil, err
		}
		out.Tenants = append(out.Tenants, TenantChoice{ID: o.ID, Name: o.Name, Slug: o.Slug, Grantable: g})
	}
	return out, nil
}

// ConsentInfo returns what the consent page shows for a valid request.
func (s *Server) ConsentInfo(ctx context.Context, p *identity.Principal, r AuthorizeRequest) (*Consent, error) {
	if err := person(p); err != nil {
		return nil, err
	}
	c, scopes, err := s.CheckAuthorize(ctx, r)
	if err != nil {
		return nil, err
	}
	return s.consent(ctx, p, c, scopes)
}

// Approval answers a consent page.
type Approval struct {
	AuthorizeRequest
	// TenantID is the organization the person picked (third-party clients).
	TenantID string
	Approve  bool
}

// Approve records the person's answer and returns where to send the
// browser: the redirect URI with a code, or with error=access_denied.
func (s *Server) Approve(ctx context.Context, p *identity.Principal, a Approval) (string, error) {
	if err := person(p); err != nil {
		return "", err
	}
	c, scopes, err := s.CheckAuthorize(ctx, a.AuthorizeRequest)
	if err != nil {
		var e *Error
		if c != nil && errors.As(err, &e) && e.Code != ErrInvalidRedirect.Code {
			return ErrorRedirect(a.RedirectURI, a.State, err), nil
		}
		return "", err
	}
	if !a.Approve {
		return ErrorRedirect(a.RedirectURI, a.State, ErrAccessDenied), nil
	}
	tenant := ""
	if !c.FirstParty {
		if a.TenantID == "" {
			return "", ErrInvalidRequest
		}
		if _, err := s.id.Org(ctx, p, a.TenantID); err != nil {
			return "", err
		}
		g, err := s.id.GrantableScopes(ctx, p.AccountID, a.TenantID, scopes)
		if err != nil {
			return "", err
		}
		if len(g) != len(scopes) {
			return "", ErrInvalidScope
		}
		tenant = a.TenantID
	}
	code := randomSecret()
	now := s.id.Now()
	k := &Code{
		ID: nitrouuid.NewString(), Hash: hashSecret(code), ClientID: c.ID, AccountID: p.AccountID, TenantID: tenant,
		Scopes: scopes, AMR: slices.Clone(p.AMR), RedirectURI: a.RedirectURI, Challenge: a.CodeChallenge,
		ExpiresAt: now.Add(s.cfg.CodeTTL), CreatedAt: now,
	}
	if err := s.store.CreateCode(ctx, k); err != nil {
		return "", err
	}
	return withQuery(a.RedirectURI, map[string]string{"code": code, "state": a.State}), nil
}

// TokenRequest is a token endpoint call.
type TokenRequest struct {
	GrantType    string
	ClientID     string
	Code         string
	RedirectURI  string
	CodeVerifier string
	RefreshToken string
	DeviceCode   string
}

// Tokens is a token response (RFC 6749 §5.1).
type Tokens struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

// GrantDeviceCode is the device grant type (RFC 8628 §3.4).
const GrantDeviceCode = "urn:ietf:params:oauth:grant-type:device_code"

// Token exchanges a code, a refresh token or a device code.
func (s *Server) Token(ctx context.Context, r TokenRequest, m identity.Meta) (*Tokens, error) {
	c, err := s.client(ctx, r.ClientID)
	if err != nil {
		return nil, err
	}
	var cr *identity.Credentials
	switch r.GrantType {
	case "authorization_code":
		cr, err = s.exchangeCode(ctx, c, r, m)
	case "refresh_token":
		if c.FirstParty {
			cr, err = s.id.Refresh(ctx, r.RefreshToken, m)
		} else {
			cr, err = s.id.RefreshClient(ctx, r.RefreshToken, c.ID, m)
		}
		if err != nil && !isOAuth(err) {
			err = ErrInvalidGrant
		}
	case GrantDeviceCode:
		cr, err = s.pollDevice(ctx, c, r.DeviceCode, m)
	default:
		return nil, ErrUnsupportedType
	}
	if err != nil {
		return nil, err
	}
	return &Tokens{
		AccessToken: cr.AccessToken, TokenType: "Bearer", ExpiresIn: cr.ExpiresIn,
		RefreshToken: cr.RefreshToken, Scope: strings.Join(cr.Session.Scopes, " "),
	}, nil
}

func isOAuth(err error) bool {
	var e *Error
	return errors.As(err, &e)
}

func (s *Server) exchangeCode(ctx context.Context, c *Client, r TokenRequest, m identity.Meta) (*identity.Credentials, error) {
	if r.Code == "" || len(r.Code) > 128 {
		return nil, ErrInvalidGrant
	}
	k, err := s.store.ConsumeCode(ctx, hashSecret(r.Code))
	if errors.Is(err, ErrNotFound) {
		return nil, ErrInvalidGrant
	}
	if err != nil {
		return nil, err
	}
	if !s.id.Now().Before(k.ExpiresAt) || k.ClientID != c.ID || k.RedirectURI != r.RedirectURI || !verifyPKCE(k.Challenge, r.CodeVerifier) {
		return nil, ErrInvalidGrant
	}
	return s.issue(ctx, c, k.AccountID, k.TenantID, k.Scopes, k.AMR, m)
}

// issue starts the session of a grant.
func (s *Server) issue(ctx context.Context, c *Client, accountID, tenant string, scopes, amr []string, m identity.Meta) (*identity.Credentials, error) {
	in := identity.SessionInput{Kind: identity.KindToken, AMR: amr, Idle: s.cfg.GrantIdle, Absolute: s.cfg.GrantAbsolute}
	if !c.FirstParty {
		in.TenantID, in.ClientID, in.Scopes = tenant, c.ID, scopes
	}
	m.UserAgent = clip(c.Name+" ("+m.UserAgent+")", 512)
	cr, err := s.id.IssueSession(ctx, accountID, in, m)
	if errors.Is(err, identity.ErrInvalidScope) {
		return nil, ErrInvalidScope // the person lost the role meanwhile
	}
	if errors.Is(err, identity.ErrAccountDisabled) || errors.Is(err, identity.ErrNotFound) {
		return nil, ErrInvalidGrant
	}
	return cr, err
}

// Revoke ends the grant of a token issued to clientID (RFC 7009).
func (s *Server) Revoke(ctx context.Context, token, clientID string) error {
	c, err := s.client(ctx, clientID)
	if err != nil {
		return err
	}
	if len(token) > 4096 {
		return nil
	}
	cid := c.ID
	if c.FirstParty {
		cid = ""
	}
	return s.id.RevokeToken(ctx, token, cid)
}

// DeviceStart is what a device shows and polls with (RFC 8628 §3.2).
type DeviceStart struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// StartDevice begins a device authorization.
func (s *Server) StartDevice(ctx context.Context, clientID, scope, deviceName string) (*DeviceStart, error) {
	c, err := s.client(ctx, clientID)
	if err != nil {
		return nil, err
	}
	var scopes []string
	if !c.FirstParty {
		if scopes, err = s.scopesOf(scope); err != nil {
			return nil, err
		}
	}
	code := randomSecret()
	now := s.id.Now()
	for range 5 {
		user := newUserCode()
		if _, err := s.store.DeviceByUserCode(ctx, user, now); !errors.Is(err, ErrNotFound) {
			if err != nil {
				return nil, err
			}
			continue // collides with a pending one
		}
		d := &DeviceAuth{
			ID: nitrouuid.NewString(), Hash: hashSecret(code), UserCode: user, ClientID: c.ID,
			DeviceName: clip(deviceName, 80), Scopes: scopes, Status: DevicePending,
			ExpiresAt: now.Add(s.cfg.DeviceTTL), CreatedAt: now,
		}
		if err := s.store.CreateDevice(ctx, d); err != nil {
			return nil, err
		}
		page := s.appURL + s.cfg.DevicePath
		return &DeviceStart{
			DeviceCode: code, UserCode: user, VerificationURI: page,
			VerificationURIComplete: withQuery(page, map[string]string{"code": user}),
			ExpiresIn:               int(s.cfg.DeviceTTL.Seconds()), Interval: int(s.cfg.DeviceInterval.Seconds()),
		}, nil
	}
	return nil, errors.New("oauthserver: no free user code")
}

func (s *Server) pollDevice(ctx context.Context, c *Client, code string, m identity.Meta) (*identity.Credentials, error) {
	if code == "" || len(code) > 128 {
		return nil, ErrExpired
	}
	d, err := s.store.DeviceByHash(ctx, hashSecret(code))
	if errors.Is(err, ErrNotFound) {
		return nil, ErrExpired
	}
	if err != nil {
		return nil, err
	}
	now := s.id.Now()
	if d.ClientID != c.ID || !now.Before(d.ExpiresAt) || d.Status == DeviceUsed {
		return nil, ErrExpired
	}
	switch d.Status {
	case DeviceDenied:
		return nil, ErrAccessDenied
	case DevicePending:
		slow := d.LastPollAt != nil && now.Sub(*d.LastPollAt) < s.cfg.DeviceInterval-s.cfg.DeviceInterval/10
		_ = s.store.TouchDevice(ctx, d.ID, now)
		if slow {
			return nil, ErrSlowDown
		}
		return nil, ErrPending
	}
	used := d.clone()
	used.Status = DeviceUsed
	ok, err := s.store.UpdateDevice(ctx, used, DeviceApproved)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrExpired // another poll took it
	}
	return s.issue(ctx, c, d.AccountID, d.TenantID, d.Scopes, d.AMR, m)
}

// DeviceInfo is what the device page shows before the person answers.
type DeviceInfo struct {
	UserCode   string `json:"user_code"`
	DeviceName string `json:"device_name"`
	Consent
}

// Device describes a pending device authorization for the person.
func (s *Server) Device(ctx context.Context, p *identity.Principal, userCode string) (*DeviceInfo, error) {
	if err := person(p); err != nil {
		return nil, err
	}
	d, c, err := s.pendingDevice(ctx, userCode)
	if err != nil {
		return nil, err
	}
	co, err := s.consent(ctx, p, c, d.Scopes)
	if err != nil {
		return nil, err
	}
	return &DeviceInfo{UserCode: d.UserCode, DeviceName: d.DeviceName, Consent: *co}, nil
}

func (s *Server) pendingDevice(ctx context.Context, userCode string) (*DeviceAuth, *Client, error) {
	code := NormalizeUserCode(userCode)
	if code == "" {
		return nil, nil, ErrUnknownUserCode
	}
	d, err := s.store.DeviceByUserCode(ctx, code, s.id.Now())
	if errors.Is(err, ErrNotFound) {
		return nil, nil, ErrUnknownUserCode
	}
	if err != nil {
		return nil, nil, err
	}
	c, err := s.client(ctx, d.ClientID)
	if err != nil {
		return nil, nil, ErrUnknownUserCode
	}
	return d, c, nil
}

// AnswerDevice approves (for tenantID, with third-party clients) or denies
// a device authorization. The device's session inherits how the person
// authenticated (AMR): a second factor counts on the device too.
func (s *Server) AnswerDevice(ctx context.Context, p *identity.Principal, userCode string, approve bool, tenantID string) error {
	if err := person(p); err != nil {
		return err
	}
	d, c, err := s.pendingDevice(ctx, userCode)
	if err != nil {
		return err
	}
	next := d.clone()
	if !approve {
		next.Status = DeviceDenied
	} else {
		if !c.FirstParty {
			if tenantID == "" {
				return ErrInvalidRequest
			}
			if _, err := s.id.Org(ctx, p, tenantID); err != nil {
				return err
			}
			g, err := s.id.GrantableScopes(ctx, p.AccountID, tenantID, d.Scopes)
			if err != nil {
				return err
			}
			if len(g) != len(d.Scopes) {
				return ErrInvalidScope
			}
			next.TenantID = tenantID
		}
		next.Status, next.AccountID, next.AMR = DeviceApproved, p.AccountID, slices.Clone(p.AMR)
	}
	ok, err := s.store.UpdateDevice(ctx, next, DevicePending)
	if err != nil {
		return err
	}
	if !ok {
		return ErrUnknownUserCode
	}
	return nil
}

// Grant is a client the person allowed: one of their delegated sessions.
type Grant struct {
	ID         string    `json:"id"`
	ClientID   string    `json:"client_id"`
	ClientName string    `json:"client_name"`
	TenantID   string    `json:"tenant_id"`
	Scopes     []string  `json:"scopes"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
}

// Grants lists the person's active grants, newest first.
func (s *Server) Grants(ctx context.Context, p *identity.Principal) ([]Grant, error) {
	if err := person(p); err != nil {
		return nil, err
	}
	list, err := s.id.Sessions(ctx, p)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	out := []Grant{}
	for _, x := range list {
		if x.ClientID == "" {
			continue
		}
		name, ok := names[x.ClientID]
		if !ok {
			if c, err := s.client(ctx, x.ClientID); err == nil {
				name = c.Name
			}
			names[x.ClientID] = name
		}
		out = append(out, Grant{ID: x.ID, ClientID: x.ClientID, ClientName: name, TenantID: x.TenantID,
			Scopes: slices.Clone(x.Scopes), CreatedAt: x.CreatedAt, LastUsedAt: x.LastUsedAt})
	}
	slices.SortFunc(out, func(a, b Grant) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

// RevokeGrant ends one of the person's grants.
func (s *Server) RevokeGrant(ctx context.Context, p *identity.Principal, grantID string, m identity.Meta) error {
	grants, err := s.Grants(ctx, p)
	if err != nil {
		return err
	}
	for _, g := range grants {
		if g.ID == grantID {
			return s.id.RevokeSession(ctx, p, grantID, m)
		}
	}
	return identity.ErrNotFound
}

// Cleanup removes expired codes and device authorizations; run it
// periodically.
func (s *Server) Cleanup(ctx context.Context) (int, error) {
	return s.store.DeleteExpired(ctx, s.id.Now().Add(-time.Hour))
}
