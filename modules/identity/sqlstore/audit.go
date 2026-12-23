package sqlstore

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/blinq/v3/field"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/audit"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
)

// AuditStore implements audit.Store on the same database (table
// {prefix}audit_log, migration 00010).
type AuditStore struct {
	db   *sqladapter.DB
	rows *sqladapter.Store[auditLogRow]
	c    auditLogCols
}

var _ audit.Store = (*AuditStore)(nil)

var auditOnce sync.Map // *Store → *AuditStore

// Audit returns the audit.Store of this database:
//
//	log := audit.New(id, store.Audit())
func (s *Store) Audit() *AuditStore {
	if v, ok := auditOnce.Load(s); ok {
		return v.(*AuditStore)
	}
	t := s.prefix + "audit_log"
	str := func(c string) field.Field[string] { return field.Col[string](t, c) }
	o := &AuditStore{
		db:   s.db,
		rows: sqladapter.StoreOf[auditLogRow](s.db, t),
		c: auditLogCols{
			At: field.Col[time.Time](t, "at"), Service: str("service"), ActorID: str("actor_id"), OrgID: str("org_id"),
			Action: str("action"), ID: str("id"),
		},
	}
	v, _ := auditOnce.LoadOrStore(s, o)
	return v.(*AuditStore)
}

type auditLogRow struct {
	ID         nitrouuid.UUID `db:"id"`
	At         time.Time      `db:"at"`
	Service    string         `db:"service"`
	ActorType  string         `db:"actor_type"`
	ActorID    string         `db:"actor_id"`
	ActorEmail string         `db:"actor_email"`
	ClientID   string         `db:"client_id"`
	OrgID      string         `db:"org_id"`
	Action     string         `db:"action"`
	Targets    string         `db:"targets"`
	Status     int            `db:"status"`
	IP         string         `db:"ip"`
	UserAgent  string         `db:"user_agent"`
	RequestID  string         `db:"request_id"`
}

type auditLogCols struct {
	At                                  field.Field[time.Time]
	ID, Service, ActorID, OrgID, Action field.Field[string]
}

func (o *AuditStore) Append(ctx context.Context, entries []audit.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	return o.db.InTx(ctx, func(ctx context.Context) error {
		for _, e := range entries {
			id := uid(e.ID)
			if id == (nitrouuid.UUID{}) {
				id = uid(nitrouuid.NewString())
			}
			if _, err := o.rows.Insert(ctx, &auditLogRow{
				ID: id, At: utc(e.At), Service: e.Service, ActorType: e.ActorType, ActorID: e.ActorID, ActorEmail: e.ActorEmail,
				ClientID: e.ClientID, OrgID: e.OrgID, Action: e.Action, Targets: strings.Join(e.Targets, " "), Status: e.Status,
				IP: e.IP, UserAgent: e.UserAgent, RequestID: e.RequestID,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (o *AuditStore) Query(ctx context.Context, q audit.Query) ([]audit.Entry, error) {
	limit := q.Limit
	if limit <= 0 || limit > audit.MaxEntries {
		limit = audit.MaxEntries
	}
	qq := o.rows.Query()
	if q.OrgID != "" {
		qq = qq.Where(o.c.OrgID.Eq(q.OrgID))
	}
	if q.ActorID != "" {
		qq = qq.Where(o.c.ActorID.Eq(q.ActorID))
	}
	if q.Service != "" {
		qq = qq.Where(o.c.Service.Eq(q.Service))
	}
	if q.ActionPrefix != "" {
		qq = qq.Where(o.c.Action.StartsWith(q.ActionPrefix))
	}
	if !q.Since.IsZero() {
		qq = qq.Where(o.c.At.Gte(utc(q.Since)))
	}
	if !q.Until.IsZero() {
		qq = qq.Where(o.c.At.Lt(utc(q.Until)))
	}
	rows, err := o.rows.Find(ctx, qq.OrderBy(o.c.At.OrderDesc(), o.c.ID.OrderDesc()).Take(limit))
	if err != nil {
		return nil, err
	}
	out := make([]audit.Entry, 0, len(rows))
	for _, r := range rows {
		out = append(out, audit.Entry{
			ID: r.ID.String(), At: utc(r.At), Service: r.Service, ActorType: r.ActorType, ActorID: r.ActorID, ActorEmail: r.ActorEmail,
			ClientID: r.ClientID, OrgID: r.OrgID, Action: r.Action, Targets: strings.Fields(r.Targets), Status: r.Status,
			IP: r.IP, UserAgent: r.UserAgent, RequestID: r.RequestID,
		})
	}
	return out, nil
}

func (o *AuditStore) Prune(ctx context.Context, before time.Time) (int, error) {
	n, err := o.rows.DeleteWhere(ctx, o.rows.Query().Where(o.c.At.Lt(utc(before))))
	return int(n), err
}
