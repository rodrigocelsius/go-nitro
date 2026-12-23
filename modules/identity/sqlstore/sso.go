package sqlstore

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/blinq/v3/field"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/sso"
)

// SSOStore implements sso.Store on the same database (tables
// {prefix}sso_*, migration 00009).
type SSOStore struct {
	db      *sqladapter.DB
	conns   *sqladapter.Store[ssoConnRow]
	domains *sqladapter.Store[ssoDomainRow]
	used    *sqladapter.Store[ssoAssertionRow]
	cc      ssoConnCols
	dc      ssoDomainCols
	ac      ssoAssertionCols
}

var _ sso.Store = (*SSOStore)(nil)

var ssoOnce sync.Map // *Store → *SSOStore

// SSO returns the sso.Store of this database:
//
//	svc, _ := sso.New(id, saml.Protocol{}, cfg, sso.WithStore(store.SSO()), sso.WithRoles(...))
func (s *Store) SSO() *SSOStore {
	if v, ok := ssoOnce.Load(s); ok {
		return v.(*SSOStore)
	}
	p := s.prefix
	ct, dt, at := p+"sso_connections", p+"sso_domains", p+"sso_assertions"
	str := func(t, c string) field.Field[string] { return field.Col[string](t, c) }
	o := &SSOStore{
		db:      s.db,
		conns:   sqladapter.StoreOf[ssoConnRow](s.db, ct),
		domains: sqladapter.StoreOf[ssoDomainRow](s.db, dt),
		used:    sqladapter.StoreOf[ssoAssertionRow](s.db, at),
		cc: ssoConnCols{
			OrgID: str(ct, "org_id"), EntityID: str(ct, "idp_entity_id"), SSOURL: str(ct, "idp_sso_url"), Cert: str(ct, "idp_certificate"),
			Role: str(ct, "default_role"), Enforce: field.Col[bool](ct, "enforce"), UpdatedAt: field.Col[time.Time](ct, "updated_at"),
		},
		dc: ssoDomainCols{OrgID: str(dt, "org_id"), Name: str(dt, "name"), Position: field.Col[int](dt, "position"), VerifiedAt: field.Col[*time.Time](dt, "verified_at")},
		ac: ssoAssertionCols{ID: str(at, "id"), ExpiresAt: field.Col[time.Time](at, "expires_at")},
	}
	v, _ := ssoOnce.LoadOrStore(s, o)
	return v.(*SSOStore)
}

type ssoConnRow struct {
	OrgID     string    `db:"org_id"`
	EntityID  string    `db:"idp_entity_id"`
	SSOURL    string    `db:"idp_sso_url"`
	Cert      string    `db:"idp_certificate"`
	Role      string    `db:"default_role"`
	Enforce   bool      `db:"enforce"`
	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`
}

type ssoConnCols struct {
	OrgID, EntityID, SSOURL, Cert, Role field.Field[string]
	Enforce                             field.Field[bool]
	UpdatedAt                           field.Field[time.Time]
}

type ssoDomainRow struct {
	OrgID      string     `db:"org_id"`
	Name       string     `db:"name"`
	Token      string     `db:"token"`
	Position   int        `db:"position"`
	VerifiedAt *time.Time `db:"verified_at"`
}

type ssoDomainCols struct {
	OrgID, Name field.Field[string]
	Position    field.Field[int]
	VerifiedAt  field.Field[*time.Time]
}

type ssoAssertionRow struct {
	ID        string    `db:"id"`
	ExpiresAt time.Time `db:"expires_at"`
}

type ssoAssertionCols struct {
	ID        field.Field[string]
	ExpiresAt field.Field[time.Time]
}

func (o *SSOStore) load(ctx context.Context, r *ssoConnRow) (*sso.Connection, error) {
	rows, err := o.domains.Find(ctx, o.domains.Query().Where(o.dc.OrgID.Eq(r.OrgID)).OrderBy(o.dc.Position.OrderAsc(), o.dc.Name.OrderAsc()))
	if err != nil {
		return nil, err
	}
	c := &sso.Connection{OrgID: r.OrgID, IdPEntityID: r.EntityID, IdPSSOURL: r.SSOURL, IdPCertificate: r.Cert, DefaultRole: r.Role,
		Enforce: r.Enforce, Domains: make([]sso.Domain, 0, len(rows)), CreatedAt: utc(r.CreatedAt), UpdatedAt: utc(r.UpdatedAt)}
	for _, d := range rows {
		c.Domains = append(c.Domains, sso.Domain{Name: d.Name, Token: d.Token, VerifiedAt: utcPtr(d.VerifiedAt)})
	}
	return c, nil
}

func (o *SSOStore) Connection(ctx context.Context, orgID string) (*sso.Connection, error) {
	r, err := o.conns.FindOne(ctx, o.conns.Query().Where(o.cc.OrgID.Eq(orgID)))
	if err != nil {
		if notFound(err) != err {
			return nil, sso.ErrNotEnabled
		}
		return nil, err
	}
	return o.load(ctx, r)
}

func (o *SSOStore) ConnectionByDomain(ctx context.Context, domain string) (*sso.Connection, error) {
	if domain == "" {
		return nil, sso.ErrNotEnabled
	}
	d, err := o.domains.FindOne(ctx, o.domains.Query().Where(o.dc.Name.Eq(domain)).Where(o.dc.VerifiedAt.IsNotNull()))
	if err != nil {
		if notFound(err) != err {
			return nil, sso.ErrNotEnabled
		}
		return nil, err
	}
	return o.Connection(ctx, d.OrgID)
}

func (o *SSOStore) SaveConnection(ctx context.Context, c *sso.Connection) error {
	err := o.db.InTx(ctx, func(ctx context.Context) error {
		n, err := o.conns.UpdateWhere(ctx, o.conns.Query().Where(o.cc.OrgID.Eq(c.OrgID)),
			o.cc.EntityID.Set(c.IdPEntityID), o.cc.SSOURL.Set(c.IdPSSOURL), o.cc.Cert.Set(c.IdPCertificate),
			o.cc.Role.Set(c.DefaultRole), o.cc.Enforce.Set(c.Enforce), o.cc.UpdatedAt.Set(utc(c.UpdatedAt)))
		if err != nil {
			return err
		}
		if n == 0 {
			if _, err := o.conns.Insert(ctx, &ssoConnRow{OrgID: c.OrgID, EntityID: c.IdPEntityID, SSOURL: c.IdPSSOURL, Cert: c.IdPCertificate,
				Role: c.DefaultRole, Enforce: c.Enforce, CreatedAt: utc(c.CreatedAt), UpdatedAt: utc(c.UpdatedAt)}); err != nil {
				return err
			}
		}
		if _, err := o.domains.DeleteWhere(ctx, o.domains.Query().Where(o.dc.OrgID.Eq(c.OrgID))); err != nil {
			return err
		}
		for i, d := range c.Domains {
			if _, err := o.domains.Insert(ctx, &ssoDomainRow{OrgID: c.OrgID, Name: d.Name, Token: d.Token, Position: i, VerifiedAt: utcPtr(d.VerifiedAt)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && uniqueViolation(err) {
		return errors.Join(sso.ErrDomainTaken, err)
	}
	return err
}

func (o *SSOStore) DeleteConnection(ctx context.Context, orgID string) error {
	return o.db.InTx(ctx, func(ctx context.Context) error {
		if _, err := o.domains.DeleteWhere(ctx, o.domains.Query().Where(o.dc.OrgID.Eq(orgID))); err != nil {
			return err
		}
		_, err := o.conns.DeleteWhere(ctx, o.conns.Query().Where(o.cc.OrgID.Eq(orgID)))
		return err
	})
}

func (o *SSOStore) UseAssertion(ctx context.Context, id string, expires time.Time) (bool, error) {
	if _, err := o.used.Insert(ctx, &ssoAssertionRow{ID: id, ExpiresAt: utc(expires)}); err != nil {
		if uniqueViolation(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (o *SSOStore) PruneAssertions(ctx context.Context, before time.Time) (int, error) {
	n, err := o.used.DeleteWhere(ctx, o.used.Query().Where(o.ac.ExpiresAt.Lt(utc(before))))
	return int(n), err
}
