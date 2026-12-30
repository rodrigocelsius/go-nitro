package sso

import (
	"context"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
)

// Config of the Service.
type Config struct {
	// BaseURL is the public URL where Mount serves (e.g.
	// "https://api.example.com/sso"): entity ids, the assertion consumer
	// service and metadata live under it. Required.
	BaseURL string
	// RecordPrefix names the TXT records that prove domains,
	// "_<prefix>-sso.<domain>" = "<prefix>-sso=<token>" (default "nitro").
	RecordPrefix string
}

// Service is enterprise single sign-on for organizations.
type Service struct {
	id     *identity.Identity
	proto  Protocol
	store  Store
	cfg    Config
	roles  []string
	lookup func(ctx context.Context, name string) ([]string, error)
}

// Option customizes New.
type Option func(*Service)

// WithStore sets the Store (default: a MemoryStore).
func WithStore(s Store) Option { return func(sv *Service) { sv.store = s } }

// WithRoles lists the roles a connection may give the accounts it brings
// in (never the owner role). Required.
func WithRoles(roles ...string) Option { return func(sv *Service) { sv.roles = slices.Clone(roles) } }

// WithLookupTXT replaces the DNS lookup of domain proofs (tests).
func WithLookupTXT(fn func(ctx context.Context, name string) ([]string, error)) Option {
	return func(sv *Service) { sv.lookup = fn }
}

// New returns a Service. It registers a sign-in check on id: accounts of
// an enforcing organization's verified domains sign in only through it
// (accounts holding a global role excepted).
func New(id *identity.Identity, proto Protocol, cfg Config, opts ...Option) (*Service, error) {
	s := &Service{id: id, proto: proto, cfg: cfg, lookup: net.DefaultResolver.LookupTXT}
	for _, o := range opts {
		o(s)
	}
	if !id.OrganizationsEnabled() {
		return nil, errors.New("sso: identity needs WithOrganizations")
	}
	if proto == nil {
		return nil, errors.New("sso: a Protocol is required (identity/saml)")
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, errors.New("sso: Config.BaseURL must be an absolute URL")
	}
	s.cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if s.cfg.RecordPrefix == "" {
		s.cfg.RecordPrefix = "nitro"
	}
	if len(s.roles) == 0 {
		return nil, errors.New("sso: WithRoles is required")
	}
	for _, r := range s.roles {
		if r == id.OwnerRole() || !id.Authorizer().HasRole(r) {
			return nil, errors.New("sso: role " + r + " cannot be given by single sign-on")
		}
	}
	if s.store == nil {
		s.store = NewMemoryStore()
	}
	id.AddSignInCheck(s.enforce)
	return s, nil
}

// Provider is the linked-identity provider name of an organization.
func Provider(orgID string) string { return "sso:" + orgID }

// ServiceProvider is how the identity provider knows this service for an
// organization.
func (s *Service) ServiceProvider(orgID string) ServiceProvider {
	return ServiceProvider{EntityID: s.cfg.BaseURL + "/" + orgID, ACSURL: s.cfg.BaseURL + "/" + orgID + "/acs"}
}

// View is an organization's single sign-on as its administrators see it.
type View struct {
	Enabled         bool            `json:"enabled"`
	Connection      *Connection     `json:"connection,omitempty"`
	ServiceProvider ServiceProvider `json:"service_provider"`
	MetadataURL     string          `json:"metadata_url"`
	RecordPrefix    string          `json:"record_prefix"`
	Roles           []string        `json:"roles"`
}

func (s *Service) view(orgID string, c *Connection) *View {
	return &View{
		Enabled: c != nil, Connection: c, ServiceProvider: s.ServiceProvider(orgID),
		MetadataURL: s.cfg.BaseURL + "/" + orgID + "/metadata", RecordPrefix: s.cfg.RecordPrefix, Roles: slices.Clone(s.roles),
	}
}

// Settings is the organization's single sign-on (members.manage).
func (s *Service) Settings(ctx context.Context, p *identity.Principal, orgID string) (*View, error) {
	if _, err := s.id.OrgAccess(ctx, p, orgID, identity.PermMembersManage); err != nil {
		return nil, err
	}
	c, err := s.store.Connection(ctx, orgID)
	if errors.Is(err, ErrNotEnabled) {
		return s.view(orgID, nil), nil
	}
	if err != nil {
		return nil, err
	}
	return s.view(orgID, c), nil
}

// Input is what administrators set.
type Input struct {
	IdPEntityID    string `json:"idp_entity_id"`
	IdPSSOURL      string `json:"idp_sso_url"`
	IdPCertificate string `json:"idp_certificate"`
	// IdPMetadata is the provider's metadata document; it fills the three
	// fields above.
	IdPMetadata string   `json:"idp_metadata"`
	Domains     []string `json:"domains"`
	DefaultRole string   `json:"default_role"`
	Enforce     bool     `json:"enforce"`
}

// Configure sets the identity provider (orgs.manage, sudo, and the caller
// must be able to give the default role). Domains keep their proof; new
// ones wait for theirs.
func (s *Service) Configure(ctx context.Context, p *identity.Principal, orgID string, in Input) (*View, error) {
	if _, err := s.id.OrgAccess(ctx, p, orgID, identity.PermOrgsManage); err != nil {
		return nil, err
	}
	if in.DefaultRole == "" {
		in.DefaultRole = s.roles[len(s.roles)-1]
	}
	if !slices.Contains(s.roles, in.DefaultRole) {
		return nil, invalid("default_role must be one of %s", strings.Join(s.roles, ", "))
	}
	if err := s.id.MayGrant(ctx, p, orgID, true, in.DefaultRole); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.IdPMetadata) != "" {
		mp, ok := s.proto.(MetadataParser)
		if !ok {
			return nil, invalid("idp_metadata is not supported: set the provider's fields")
		}
		m, err := mp.ParseMetadata([]byte(in.IdPMetadata))
		if err != nil {
			return nil, err
		}
		in.IdPEntityID, in.IdPSSOURL, in.IdPCertificate = m.EntityID, m.SSOURL, m.Certificate
	}
	domains, err := NormalizeDomains(in.Domains)
	if err != nil {
		return nil, err
	}
	now := s.id.Now()
	c, err := s.store.Connection(ctx, orgID)
	if errors.Is(err, ErrNotEnabled) {
		c, err = &Connection{OrgID: orgID, CreatedAt: now}, nil
	}
	if err != nil {
		return nil, err
	}
	c.IdPEntityID, c.IdPSSOURL = strings.TrimSpace(in.IdPEntityID), strings.TrimSpace(in.IdPSSOURL)
	c.IdPCertificate, c.DefaultRole, c.Enforce, c.UpdatedAt = strings.TrimSpace(in.IdPCertificate), in.DefaultRole, in.Enforce, now
	if err := c.Validate(); err != nil {
		return nil, err
	}
	next := make([]Domain, 0, len(domains))
	for _, name := range domains {
		if i := slices.IndexFunc(c.Domains, func(d Domain) bool { return d.Name == name }); i >= 0 {
			next = append(next, c.Domains[i])
		} else {
			next = append(next, Domain{Name: name, Token: newToken()})
		}
	}
	c.Domains = next
	if err := s.store.SaveConnection(ctx, c); err != nil {
		return nil, err
	}
	return s.view(orgID, c), nil
}

// VerifyDomains looks up the TXT record of each domain not yet proved
// (orgs.manage). A domain another organization proved first stays
// unverified.
func (s *Service) VerifyDomains(ctx context.Context, p *identity.Principal, orgID string) (*View, error) {
	if _, err := s.id.OrgAccess(ctx, p, orgID, identity.PermOrgsManage); err != nil {
		return nil, err
	}
	c, err := s.store.Connection(ctx, orgID)
	if err != nil {
		return nil, err
	}
	changed := false
	for i, d := range c.Domains {
		if d.Verified() {
			continue
		}
		if other, err := s.store.ConnectionByDomain(ctx, d.Name); err == nil && other.OrgID != orgID {
			continue
		}
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		records, err := s.lookup(lctx, RecordName(s.cfg.RecordPrefix, d.Name))
		cancel()
		if err != nil {
			continue
		}
		if slices.Contains(records, RecordValue(s.cfg.RecordPrefix, d.Token)) {
			now := s.id.Now()
			c.Domains[i].VerifiedAt, changed = &now, true
		}
	}
	if changed {
		c.UpdatedAt = s.id.Now()
		if err := s.store.SaveConnection(ctx, c); err != nil {
			return nil, err
		}
	}
	return s.view(orgID, c), nil
}

// Disable removes the identity provider (orgs.manage and sudo).
func (s *Service) Disable(ctx context.Context, p *identity.Principal, orgID string) error {
	if _, err := s.id.OrgAccess(ctx, p, orgID, identity.PermOrgsManage); err != nil {
		return err
	}
	if err := s.id.MayGrant(ctx, p, orgID, true); err != nil {
		return err
	}
	return s.store.DeleteConnection(ctx, orgID)
}

// connection is a live organization's connection.
func (s *Service) connection(ctx context.Context, idOrSlug string) (*Connection, error) {
	if idOrSlug == "" || len(idOrSlug) > 64 {
		return nil, ErrNotEnabled
	}
	o, err := s.id.LookupOrg(ctx, idOrSlug)
	if errors.Is(err, identity.ErrNotFound) || err == nil && o.DeletedAt != nil {
		return nil, ErrNotEnabled
	}
	if err != nil {
		return nil, err
	}
	return s.store.Connection(ctx, o.ID)
}

// Metadata is the service provider's metadata of an organization.
func (s *Service) Metadata(ctx context.Context, orgID string) ([]byte, error) {
	c, err := s.connection(ctx, orgID)
	if err != nil {
		return nil, err
	}
	return s.proto.Metadata(s.ServiceProvider(c.OrgID))
}

// Discovery tells a sign-in page whether an e-mail signs in with SSO.
type Discovery struct {
	Enabled  bool   `json:"enabled"`
	Enforced bool   `json:"enforced"`
	OrgID    string `json:"org_id,omitempty"`
}

// Discover finds the connection of an e-mail's verified domain.
func (s *Service) Discover(ctx context.Context, email string) (*Discovery, error) {
	c, err := s.store.ConnectionByDomain(ctx, DomainOf(email))
	if errors.Is(err, ErrNotEnabled) {
		return &Discovery{}, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.connection(ctx, c.OrgID); err != nil {
		return &Discovery{}, nil
	}
	return &Discovery{Enabled: true, Enforced: c.Enforce, OrgID: c.OrgID}, nil
}

// Start is where the browser goes to sign in: the organization named (id
// or slug), or the one holding the e-mail's verified domain. Set cookie
// with identity's SetFederatedCookie.
func (s *Service) Start(ctx context.Context, org, email string, in identity.OAuthStartInput) (redirect, cookie string, err error) {
	var c *Connection
	if org != "" {
		c, err = s.connection(ctx, org)
	} else {
		var d *Discovery
		if d, err = s.Discover(ctx, email); err == nil && !d.Enabled {
			err = ErrNotEnabled
		} else if err == nil {
			c, err = s.connection(ctx, d.OrgID)
		}
	}
	if err != nil {
		return "", "", err
	}
	st, err := s.id.StartFederated(Provider(c.OrgID), in)
	if err != nil {
		return "", "", err
	}
	u, err := s.proto.AuthURL(c, s.ServiceProvider(c.OrgID), st.State)
	if err != nil {
		return "", "", err
	}
	return u, st.Cookie, nil
}

// Finish takes the provider's answer posted to the organization's
// assertion consumer service and returns where the browser goes (with the
// session for a cookie sign-in). The account of the e-mail (created when
// new; the provider vouches for it) joins the organization with the
// default role. An answer without RelayState (started at the provider)
// is sent back through Start, so every sign-in carries this browser's
// state.
func (s *Service) Finish(ctx context.Context, orgID, response, relayState, cookie string, m identity.Meta) *identity.OAuthResult {
	provider := Provider(orgID)
	if relayState == "" {
		return &identity.OAuthResult{Redirect: s.cfg.BaseURL + "/start?org=" + url.QueryEscape(orgID)}
	}
	fail := func(reason string) *identity.OAuthResult {
		return &identity.OAuthResult{Redirect: s.id.FailFederated(ctx, provider, cookie, reason, m)}
	}
	c, err := s.connection(ctx, orgID)
	if err != nil || c.OrgID != orgID {
		return fail("sso_not_enabled")
	}
	as, err := s.proto.Assertion(c, s.ServiceProvider(orgID), response)
	if err != nil {
		return fail("sso_rejected")
	}
	if !c.Covers(as.Email) {
		return fail("sso_domain")
	}
	if ok, err := s.store.UseAssertion(ctx, as.ID, as.Expires); err != nil || !ok {
		return fail("sso_rejected")
	}
	subject := as.Subject
	if subject == "" {
		subject = as.Email
	}
	join := func(ctx context.Context, a *identity.Account) error {
		if global, err := s.id.RolesOf(ctx, a.ID, ""); err != nil {
			return err
		} else if len(global) > 0 {
			// Platform accounts sign in with their own credentials.
			return &identity.Error{Status: ErrRejected.Status, Code: ErrRejected.Code, Message: "platform accounts do not sign in through an organization"}
		}
		_, err := s.id.JoinOrg(ctx, orgID, a.ID, c.DefaultRole, m)
		return err
	}
	return s.id.FinishFederated(ctx, provider, cookie, relayState,
		identity.FederatedUser{Subject: subject, Email: as.Email, Name: as.Name, SignUp: true}, identity.AMRSSO, join, m)
}

// enforce refuses other sign-ins of accounts an enforcing connection's
// verified domain covers.
func (s *Service) enforce(ctx context.Context, a *identity.Account, amr []string) error {
	if slices.Contains(amr, identity.AMRSSO) {
		return nil
	}
	c, err := s.store.ConnectionByDomain(ctx, DomainOf(a.Email))
	if errors.Is(err, ErrNotEnabled) {
		return nil
	}
	if err != nil {
		return err
	}
	if !c.Enforce || !c.Covers(a.Email) {
		return nil
	}
	if _, err := s.connection(ctx, c.OrgID); err != nil {
		return nil // a deleted organization enforces nothing
	}
	if global, err := s.id.RolesOf(ctx, a.ID, ""); err != nil {
		return err
	} else if len(global) > 0 {
		return nil
	}
	return identity.ErrSSORequired
}

// Prune forgets used assertion ids that expired; run it periodically.
func (s *Service) Prune(ctx context.Context) (int, error) {
	return s.store.PruneAssertions(ctx, s.id.Now().Add(-time.Minute))
}
