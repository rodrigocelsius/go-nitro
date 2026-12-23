package sqlstore

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/blinq/v3/field"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/scim"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
)

// ScimStore implements scim.Store on the same database (tables
// {prefix}scim_*, migration 00008).
type ScimStore struct {
	configs   *sqladapter.Store[scimConfigRow]
	resources *sqladapter.Store[scimResourceRow]
	cc        scimConfigCols
	rc        scimResourceCols
}

var _ scim.Store = (*ScimStore)(nil)

var scimOnce sync.Map // *Store → *ScimStore

// Scim returns the scim.Store of this database:
//
//	svc, _ := scim.New(id, scim.WithStore(store.Scim()), scim.WithRoles(...))
func (s *Store) Scim() *ScimStore {
	if v, ok := scimOnce.Load(s); ok {
		return v.(*ScimStore)
	}
	p := s.prefix
	ct, rt := p+"scim_configs", p+"scim_resources"
	str := func(t, c string) field.Field[string] { return field.Col[string](t, c) }
	o := &ScimStore{
		configs:   sqladapter.StoreOf[scimConfigRow](s.db, ct),
		resources: sqladapter.StoreOf[scimResourceRow](s.db, rt),
		cc: scimConfigCols{
			OrgID: str(ct, "org_id"), DefaultRole: str(ct, "default_role"), GroupRoles: str(ct, "group_roles"),
			TokenHash: str(ct, "token_hash"), TokenHint: str(ct, "token_hint"),
			UpdatedAt: field.Col[time.Time](ct, "updated_at"), LastUsedAt: field.Col[*time.Time](ct, "last_used_at"),
		},
		rc: scimResourceCols{
			ID: str(rt, "id"), OrgID: str(rt, "org_id"), Kind: str(rt, "kind"), ExternalID: str(rt, "external_id"),
			Name: str(rt, "name"), NameKey: str(rt, "name_key"), Data: str(rt, "data"),
			CreatedAt: field.Col[time.Time](rt, "created_at"), UpdatedAt: field.Col[time.Time](rt, "updated_at"),
		},
	}
	v, _ := scimOnce.LoadOrStore(s, o)
	return v.(*ScimStore)
}

type scimConfigRow struct {
	OrgID       string     `db:"org_id"`
	DefaultRole string     `db:"default_role"`
	GroupRoles  string     `db:"group_roles"`
	TokenHash   string     `db:"token_hash"`
	TokenHint   string     `db:"token_hint"`
	CreatedAt   time.Time  `db:"created_at"`
	UpdatedAt   time.Time  `db:"updated_at"`
	LastUsedAt  *time.Time `db:"last_used_at"`
}

type scimConfigCols struct {
	OrgID, DefaultRole, GroupRoles, TokenHash, TokenHint field.Field[string]
	UpdatedAt                                            field.Field[time.Time]
	LastUsedAt                                           field.Field[*time.Time]
}

func (r *scimConfigRow) config() *scim.Config {
	c := &scim.Config{OrgID: r.OrgID, DefaultRole: r.DefaultRole, TokenHash: r.TokenHash, TokenHint: r.TokenHint,
		CreatedAt: utc(r.CreatedAt), UpdatedAt: utc(r.UpdatedAt), LastUsedAt: utcPtr(r.LastUsedAt)}
	_ = json.Unmarshal([]byte(r.GroupRoles), &c.GroupRoles)
	if c.GroupRoles == nil {
		c.GroupRoles = map[string]string{}
	}
	return c
}

func (o *ScimStore) Config(ctx context.Context, orgID string) (*scim.Config, error) {
	r, err := o.configs.FindOne(ctx, o.configs.Query().Where(o.cc.OrgID.Eq(orgID)))
	if err != nil {
		if notFound(err) != err {
			return nil, scim.ErrNotEnabled
		}
		return nil, err
	}
	return r.config(), nil
}

func (o *ScimStore) ConfigByToken(ctx context.Context, hash string) (*scim.Config, error) {
	if hash == "" {
		return nil, scim.ErrNotFound
	}
	r, err := o.configs.FindOne(ctx, o.configs.Query().Where(o.cc.TokenHash.Eq(hash)))
	if err != nil {
		return nil, scimNotFound(err)
	}
	return r.config(), nil
}

func (o *ScimStore) SaveConfig(ctx context.Context, c *scim.Config) error {
	roles, _ := json.Marshal(c.GroupRoles)
	if c.GroupRoles == nil {
		roles = []byte("{}")
	}
	n, err := o.configs.UpdateWhere(ctx, o.configs.Query().Where(o.cc.OrgID.Eq(c.OrgID)),
		o.cc.DefaultRole.Set(c.DefaultRole), o.cc.GroupRoles.Set(string(roles)), o.cc.TokenHash.Set(c.TokenHash),
		o.cc.TokenHint.Set(c.TokenHint), o.cc.UpdatedAt.Set(utc(c.UpdatedAt)), o.cc.LastUsedAt.Set(utcPtr(c.LastUsedAt)))
	if err != nil || n > 0 {
		return err
	}
	_, err = o.configs.Insert(ctx, &scimConfigRow{
		OrgID: c.OrgID, DefaultRole: c.DefaultRole, GroupRoles: string(roles), TokenHash: c.TokenHash, TokenHint: c.TokenHint,
		CreatedAt: utc(c.CreatedAt), UpdatedAt: utc(c.UpdatedAt), LastUsedAt: utcPtr(c.LastUsedAt),
	})
	return err
}

func (o *ScimStore) TouchConfig(ctx context.Context, orgID string, at time.Time) error {
	t := utc(at)
	_, err := o.configs.UpdateWhere(ctx, o.configs.Query().Where(o.cc.OrgID.Eq(orgID)), o.cc.LastUsedAt.Set(&t))
	return err
}

func (o *ScimStore) DeleteOrg(ctx context.Context, orgID string) error {
	if _, err := o.resources.DeleteWhere(ctx, o.resources.Query().Where(o.rc.OrgID.Eq(orgID))); err != nil {
		return err
	}
	_, err := o.configs.DeleteWhere(ctx, o.configs.Query().Where(o.cc.OrgID.Eq(orgID)))
	return err
}

type scimResourceRow struct {
	ID         nitrouuid.UUID `db:"id"`
	OrgID      string         `db:"org_id"`
	Kind       string         `db:"kind"`
	ExternalID string         `db:"external_id"`
	Name       string         `db:"name"`
	NameKey    string         `db:"name_key"`
	Data       string         `db:"data"`
	CreatedAt  time.Time      `db:"created_at"`
	UpdatedAt  time.Time      `db:"updated_at"`
}

type scimResourceCols struct {
	ID, OrgID, Kind, ExternalID, Name, NameKey, Data field.Field[string]
	CreatedAt, UpdatedAt                             field.Field[time.Time]
}

func (r *scimResourceRow) resource() *scim.Resource {
	return &scim.Resource{ID: r.ID.String(), OrgID: r.OrgID, Kind: r.Kind, ExternalID: r.ExternalID, Name: r.Name,
		Data: []byte(r.Data), CreatedAt: utc(r.CreatedAt), UpdatedAt: utc(r.UpdatedAt)}
}

func (o *ScimStore) Resources(ctx context.Context, orgID, kind string) ([]*scim.Resource, error) {
	rows, err := o.resources.Find(ctx, o.resources.Query().Where(o.rc.OrgID.Eq(orgID)).Where(o.rc.Kind.Eq(kind)).
		OrderBy(o.rc.CreatedAt.OrderAsc(), o.rc.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]*scim.Resource, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].resource())
	}
	return out, nil
}

func (o *ScimStore) Resource(ctx context.Context, orgID, kind, id string) (*scim.Resource, error) {
	if _, err := nitrouuid.Parse(id); err != nil {
		return nil, scim.ErrNotFound
	}
	r, err := o.resources.FindOne(ctx, o.resources.Query().Where(o.rc.ID.Eq(id)).Where(o.rc.OrgID.Eq(orgID)).Where(o.rc.Kind.Eq(kind)))
	if err != nil {
		return nil, scimNotFound(err)
	}
	return r.resource(), nil
}

func (o *ScimStore) CountResources(ctx context.Context, orgID string) (int, error) {
	n, err := o.resources.Count(ctx, o.resources.Query().Where(o.rc.OrgID.Eq(orgID)))
	return int(n), err
}

func (o *ScimStore) SaveResource(ctx context.Context, r *scim.Resource) error {
	if _, err := nitrouuid.Parse(r.ID); err != nil {
		return scim.ErrInvalid
	}
	if cur, err := o.resources.FindOne(ctx, o.resources.Query().Where(o.rc.ID.Eq(r.ID))); err == nil {
		if cur.OrgID != r.OrgID || cur.Kind != r.Kind {
			return scim.ErrUniqueness
		}
		_, err = o.resources.UpdateWhere(ctx, o.resources.Query().Where(o.rc.ID.Eq(r.ID)),
			o.rc.ExternalID.Set(r.ExternalID), o.rc.Name.Set(r.Name), o.rc.NameKey.Set(scim.NameKey(r.Name)),
			o.rc.Data.Set(string(r.Data)), o.rc.UpdatedAt.Set(utc(r.UpdatedAt)))
		return scimUnique(err)
	} else if notFound(err) == err {
		return err
	}
	_, err := o.resources.Insert(ctx, &scimResourceRow{
		ID: uid(r.ID), OrgID: r.OrgID, Kind: r.Kind, ExternalID: r.ExternalID, Name: r.Name, NameKey: scim.NameKey(r.Name),
		Data: string(r.Data), CreatedAt: utc(r.CreatedAt), UpdatedAt: utc(r.UpdatedAt),
	})
	return scimUnique(err)
}

func (o *ScimStore) DeleteResource(ctx context.Context, orgID, kind, id string) error {
	if _, err := nitrouuid.Parse(id); err != nil {
		return scim.ErrNotFound
	}
	n, err := o.resources.DeleteWhere(ctx, o.resources.Query().Where(o.rc.ID.Eq(id)).Where(o.rc.OrgID.Eq(orgID)).Where(o.rc.Kind.Eq(kind)))
	if err != nil {
		return err
	}
	if n == 0 {
		return scim.ErrNotFound
	}
	return nil
}

func scimNotFound(err error) error {
	if notFound(err) != err {
		return scim.ErrNotFound
	}
	return err
}

func scimUnique(err error) error {
	if err != nil && uniqueViolation(err) {
		return errors.Join(scim.ErrUniqueness, err)
	}
	return err
}
