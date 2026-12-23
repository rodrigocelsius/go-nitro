package sqlstore

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/blinq/v3/field"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/oauthserver"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
)

// OAuthStore implements oauthserver.Store on the same database (tables
// {prefix}oauth_*, migration 00007).
type OAuthStore struct {
	db      *sqladapter.DB
	clients *sqladapter.Store[oauthClientRow]
	codes   *sqladapter.Store[oauthCodeRow]
	devices *sqladapter.Store[oauthDeviceRow]
	cc      oauthClientCols
	kc      oauthCodeCols
	dc      oauthDeviceCols
}

var _ oauthserver.Store = (*OAuthStore)(nil)

var oauthOnce sync.Map // *Store → *OAuthStore

// OAuth returns the oauthserver.Store of this database:
//
//	srv, _ := oauthserver.New(id, cfg, oauthserver.WithStore(store.OAuth()))
func (s *Store) OAuth() *OAuthStore {
	if v, ok := oauthOnce.Load(s); ok {
		return v.(*OAuthStore)
	}
	p := s.prefix
	o := &OAuthStore{
		db:      s.db,
		clients: sqladapter.StoreOf[oauthClientRow](s.db, p+"oauth_clients"),
		codes:   sqladapter.StoreOf[oauthCodeRow](s.db, p+"oauth_codes"),
		devices: sqladapter.StoreOf[oauthDeviceRow](s.db, p+"oauth_devices"),
		cc:      oauthClientCols{ID: field.Col[string](p+"oauth_clients", "id"), CreatedAt: field.Col[time.Time](p+"oauth_clients", "created_at")},
		kc: oauthCodeCols{ID: field.Col[string](p+"oauth_codes", "id"), Hash: field.Col[string](p+"oauth_codes", "code_hash"),
			ExpiresAt: field.Col[time.Time](p+"oauth_codes", "expires_at")},
		dc: newOAuthDeviceCols(p + "oauth_devices"),
	}
	v, _ := oauthOnce.LoadOrStore(s, o)
	return v.(*OAuthStore)
}

type oauthClientRow struct {
	ID           string    `db:"id"`
	Name         string    `db:"name"`
	RedirectURIs string    `db:"redirect_uris"`
	CreatedAt    time.Time `db:"created_at"`
}

type oauthClientCols struct {
	ID        field.Field[string]
	CreatedAt field.Field[time.Time]
}

func (o *OAuthStore) CreateClient(ctx context.Context, c *oauthserver.Client) error {
	_, err := o.clients.Insert(ctx, &oauthClientRow{ID: c.ID, Name: c.Name, RedirectURIs: strings.Join(c.RedirectURIs, "\n"), CreatedAt: utc(c.CreatedAt)})
	return err
}

func (o *OAuthStore) ClientByID(ctx context.Context, id string) (*oauthserver.Client, error) {
	r, err := o.clients.FindOne(ctx, o.clients.Query().Where(o.cc.ID.Eq(id)))
	if err != nil {
		return nil, oauthNotFound(err)
	}
	return &oauthserver.Client{ID: r.ID, Name: r.Name, RedirectURIs: splitLines(r.RedirectURIs), CreatedAt: utc(r.CreatedAt)}, nil
}

func (o *OAuthStore) CountClientsSince(ctx context.Context, t time.Time) (int, error) {
	n, err := o.clients.Count(ctx, o.clients.Query().Where(o.cc.CreatedAt.Gte(utc(t))))
	return int(n), err
}

type oauthCodeRow struct {
	ID          nitrouuid.UUID `db:"id"`
	Hash        string         `db:"code_hash"`
	ClientID    string         `db:"client_id"`
	AccountID   string         `db:"account_id"`
	TenantID    string         `db:"tenant_id"`
	Scopes      string         `db:"scopes"`
	AMR         string         `db:"amr"`
	RedirectURI string         `db:"redirect_uri"`
	Challenge   string         `db:"challenge"`
	ExpiresAt   time.Time      `db:"expires_at"`
	CreatedAt   time.Time      `db:"created_at"`
}

type oauthCodeCols struct {
	ID, Hash  field.Field[string]
	ExpiresAt field.Field[time.Time]
}

func (o *OAuthStore) CreateCode(ctx context.Context, c *oauthserver.Code) error {
	_, err := o.codes.Insert(ctx, &oauthCodeRow{
		ID: uid(c.ID), Hash: c.Hash, ClientID: c.ClientID, AccountID: c.AccountID, TenantID: c.TenantID,
		Scopes: strings.Join(c.Scopes, " "), AMR: strings.Join(c.AMR, " "), RedirectURI: c.RedirectURI, Challenge: c.Challenge,
		ExpiresAt: utc(c.ExpiresAt), CreatedAt: utc(c.CreatedAt),
	})
	return err
}

// ConsumeCode reads the code, then deletes it by id: only the caller whose
// delete removed the row wins.
func (o *OAuthStore) ConsumeCode(ctx context.Context, hash string) (*oauthserver.Code, error) {
	r, err := o.codes.FindOne(ctx, o.codes.Query().Where(o.kc.Hash.Eq(hash)))
	if err != nil {
		return nil, oauthNotFound(err)
	}
	n, err := o.codes.DeleteWhere(ctx, o.codes.Query().Where(o.kc.ID.Eq(r.ID.String())))
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, oauthserver.ErrNotFound
	}
	return &oauthserver.Code{
		ID: r.ID.String(), Hash: r.Hash, ClientID: r.ClientID, AccountID: r.AccountID, TenantID: r.TenantID,
		Scopes: strings.Fields(r.Scopes), AMR: strings.Fields(r.AMR), RedirectURI: r.RedirectURI, Challenge: r.Challenge,
		ExpiresAt: utc(r.ExpiresAt), CreatedAt: utc(r.CreatedAt),
	}, nil
}

type oauthDeviceRow struct {
	ID         nitrouuid.UUID `db:"id"`
	Hash       string         `db:"code_hash"`
	UserCode   string         `db:"user_code"`
	ClientID   string         `db:"client_id"`
	DeviceName string         `db:"device_name"`
	Scopes     string         `db:"scopes"`
	TenantID   string         `db:"tenant_id"`
	AccountID  string         `db:"account_id"`
	AMR        string         `db:"amr"`
	Status     string         `db:"status"`
	ExpiresAt  time.Time      `db:"expires_at"`
	LastPollAt *time.Time     `db:"last_poll_at"`
	CreatedAt  time.Time      `db:"created_at"`
}

type oauthDeviceCols struct {
	ID, Hash, UserCode, Status, Scopes, TenantID, AccountID, AMR field.Field[string]
	ExpiresAt                                                    field.Field[time.Time]
	LastPollAt                                                   field.Field[*time.Time]
}

func newOAuthDeviceCols(t string) oauthDeviceCols {
	str := func(c string) field.Field[string] { return field.Col[string](t, c) }
	return oauthDeviceCols{
		ID: str("id"), Hash: str("code_hash"), UserCode: str("user_code"), Status: str("status"), Scopes: str("scopes"),
		TenantID: str("tenant_id"), AccountID: str("account_id"), AMR: str("amr"),
		ExpiresAt: field.Col[time.Time](t, "expires_at"), LastPollAt: field.Col[*time.Time](t, "last_poll_at"),
	}
}

func (r *oauthDeviceRow) device() *oauthserver.DeviceAuth {
	return &oauthserver.DeviceAuth{
		ID: r.ID.String(), Hash: r.Hash, UserCode: r.UserCode, ClientID: r.ClientID, DeviceName: r.DeviceName,
		Scopes: strings.Fields(r.Scopes), TenantID: r.TenantID, AccountID: r.AccountID, AMR: strings.Fields(r.AMR),
		Status: r.Status, ExpiresAt: utc(r.ExpiresAt), LastPollAt: utcPtr(r.LastPollAt), CreatedAt: utc(r.CreatedAt),
	}
}

func (o *OAuthStore) CreateDevice(ctx context.Context, d *oauthserver.DeviceAuth) error {
	_, err := o.devices.Insert(ctx, &oauthDeviceRow{
		ID: uid(d.ID), Hash: d.Hash, UserCode: d.UserCode, ClientID: d.ClientID, DeviceName: d.DeviceName,
		Scopes: strings.Join(d.Scopes, " "), TenantID: d.TenantID, AccountID: d.AccountID, AMR: strings.Join(d.AMR, " "),
		Status: d.Status, ExpiresAt: utc(d.ExpiresAt), LastPollAt: utcPtr(d.LastPollAt), CreatedAt: utc(d.CreatedAt),
	})
	return err
}

func (o *OAuthStore) DeviceByHash(ctx context.Context, hash string) (*oauthserver.DeviceAuth, error) {
	r, err := o.devices.FindOne(ctx, o.devices.Query().Where(o.dc.Hash.Eq(hash)))
	if err != nil {
		return nil, oauthNotFound(err)
	}
	return r.device(), nil
}

func (o *OAuthStore) DeviceByUserCode(ctx context.Context, userCode string, now time.Time) (*oauthserver.DeviceAuth, error) {
	r, err := o.devices.FindOne(ctx, o.devices.Query().Where(o.dc.UserCode.Eq(userCode)).
		Where(o.dc.Status.Eq(oauthserver.DevicePending)).Where(o.dc.ExpiresAt.Gt(utc(now))))
	if err != nil {
		return nil, oauthNotFound(err)
	}
	return r.device(), nil
}

func (o *OAuthStore) UpdateDevice(ctx context.Context, d *oauthserver.DeviceAuth, from string) (bool, error) {
	if _, err := nitrouuid.Parse(d.ID); err != nil {
		return false, nil
	}
	n, err := o.devices.UpdateWhere(ctx, o.devices.Query().Where(o.dc.ID.Eq(d.ID)).Where(o.dc.Status.Eq(from)),
		o.dc.Status.Set(d.Status), o.dc.AccountID.Set(d.AccountID), o.dc.TenantID.Set(d.TenantID),
		o.dc.Scopes.Set(strings.Join(d.Scopes, " ")), o.dc.AMR.Set(strings.Join(d.AMR, " ")))
	return n == 1, err
}

func (o *OAuthStore) TouchDevice(ctx context.Context, id string, now time.Time) error {
	if _, err := nitrouuid.Parse(id); err != nil {
		return nil
	}
	at := utc(now)
	_, err := o.devices.UpdateWhere(ctx, o.devices.Query().Where(o.dc.ID.Eq(id)), o.dc.LastPollAt.Set(&at))
	return err
}

func (o *OAuthStore) DeleteExpired(ctx context.Context, before time.Time) (int, error) {
	b := utc(before)
	n1, err := o.codes.DeleteWhere(ctx, o.codes.Query().Where(o.kc.ExpiresAt.Lt(b)))
	if err != nil {
		return 0, err
	}
	n2, err := o.devices.DeleteWhere(ctx, o.devices.Query().Where(o.dc.ExpiresAt.Lt(b)))
	return int(n1 + n2), err
}

func oauthNotFound(err error) error {
	if notFound(err) != err {
		return oauthserver.ErrNotFound
	}
	return err
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}
