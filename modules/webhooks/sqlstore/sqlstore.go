// Package sqlstore is the production webhooks.Store: BLinq over Postgres or
// SQLite (data/adapter/sql), joining the database's ambient transactions,
// with goose migrations embedded.
//
//	db, _ := sqladapter.OpenEnv(ctx)
//	_ = sqlstore.Migrate(ctx, db)
//	wh, _ := webhooks.New(cfg, webhooks.WithStore(sqlstore.New(db)))
//
// Publish inside the app's db.InTx writes the message with the business
// change (outbox). Deliveries are leased with conditional UPDATEs, so any
// number of replicas can dispatch.
package sqlstore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/blinq/v3/expr"
	"github.com/rodrigocelsius/go-nitro/blinq/v3/field"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
	pgxadapter "github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v3"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
)

// DefaultPrefix of the webhook tables.
const DefaultPrefix = "wh_"

type options struct{ prefix string }

// Option customizes New and Migrate.
type Option func(*options)

// WithPrefix changes the table prefix (default "wh_"); use the same in Migrate.
func WithPrefix(p string) Option { return func(o *options) { o.prefix = p } }

// Store implements webhooks.Store on a SQL database.
type Store struct {
	db         *sqladapter.DB
	endpoints  *sqladapter.Store[endpointRow]
	messages   *sqladapter.Store[messageRow]
	deliveries *sqladapter.Store[deliveryRow]
	attempts   *sqladapter.Store[attemptRow]
	seen       *sqladapter.Store[seenRow]
	e          endpointCols
	m          messageCols
	d          deliveryCols
	a          attemptCols
	s          seenCols
}

var _ webhooks.Store = (*Store)(nil)

// New returns a Store on db. Run Migrate (or the app's migrations) first.
func New(db *sqladapter.DB, opts ...Option) *Store {
	o := options{prefix: DefaultPrefix}
	for _, fn := range opts {
		fn(&o)
	}
	p := o.prefix
	return &Store{
		db:         db,
		endpoints:  sqladapter.StoreOf[endpointRow](db, p+"endpoints"),
		messages:   sqladapter.StoreOf[messageRow](db, p+"messages"),
		deliveries: sqladapter.StoreOf[deliveryRow](db, p+"deliveries"),
		attempts:   sqladapter.StoreOf[attemptRow](db, p+"attempts"),
		seen:       sqladapter.StoreOf[seenRow](db, p+"seen", "key"),
		e:          newEndpointCols(p + "endpoints"),
		m:          newMessageCols(p + "messages"),
		d:          newDeliveryCols(p + "deliveries"),
		a:          newAttemptCols(p + "attempts"),
		s:          newSeenCols(p + "seen"),
	}
}

// InTx implements webhooks.Store with the database's ambient transaction.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.db.InTx(ctx, fn)
}

func notFound(err error) error {
	if errors.Is(err, pgxadapter.ErrNotFound) {
		return webhooks.ErrRecordNotFound
	}
	return err
}

func uniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "23505") || strings.Contains(m, "unique constraint") || strings.Contains(m, "duplicate key")
}

func validID(id string) bool {
	_, err := nitrouuid.Parse(id)
	return err == nil
}

func uid(s string) nitrouuid.UUID {
	u, _ := nitrouuid.Parse(s)
	return u
}

func utc(t time.Time) time.Time { return t.UTC() }

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func splitTypes(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, " ")
}

// --- endpoints ---

type endpointRow struct {
	ID             nitrouuid.UUID `db:"id"`
	TenantID       string         `db:"tenant_id"`
	URL            string         `db:"url"`
	Description    string         `db:"description"`
	EventTypes     string         `db:"event_types"`
	Format         string         `db:"format"`
	Secret         string         `db:"secret"`
	PrevSecret     string         `db:"prev_secret"`
	PrevUntil      *time.Time     `db:"prev_until"`
	Status         string         `db:"status"`
	DisabledReason string         `db:"disabled_reason"`
	FailingSince   *time.Time     `db:"failing_since"`
	CreatedAt      time.Time      `db:"created_at"`
	UpdatedAt      time.Time      `db:"updated_at"`
}

func rowOfEndpoint(e *webhooks.Endpoint) *endpointRow {
	return &endpointRow{
		ID: uid(e.ID), TenantID: e.TenantID, URL: e.URL, Description: e.Description, EventTypes: strings.Join(e.EventTypes, " "), Format: e.Format,
		Secret: e.Secret, PrevSecret: e.PrevSecret, PrevUntil: utcPtr(e.PrevUntil), Status: string(e.Status),
		DisabledReason: e.DisabledReason, FailingSince: utcPtr(e.FailingSince), CreatedAt: utc(e.CreatedAt), UpdatedAt: utc(e.UpdatedAt),
	}
}

func (r *endpointRow) endpoint() *webhooks.Endpoint {
	return &webhooks.Endpoint{
		ID: r.ID.String(), TenantID: r.TenantID, URL: r.URL, Description: r.Description, EventTypes: splitTypes(r.EventTypes), Format: r.Format,
		Secret: r.Secret, PrevSecret: r.PrevSecret, PrevUntil: utcPtr(r.PrevUntil), Status: webhooks.EndpointStatus(r.Status),
		DisabledReason: r.DisabledReason, FailingSince: utcPtr(r.FailingSince), CreatedAt: utc(r.CreatedAt), UpdatedAt: utc(r.UpdatedAt),
	}
}

type endpointCols struct {
	ID, TenantID, URL, Description, EventTypes, Format, Secret, PrevSecret, Status, DisabledReason field.Field[string]
	PrevUntil, FailingSince                                                                        field.Field[*time.Time]
	CreatedAt, UpdatedAt                                                                           field.Field[time.Time]
}

func newEndpointCols(t string) endpointCols {
	s := func(c string) field.Field[string] { return field.Col[string](t, c) }
	return endpointCols{
		ID: s("id"), TenantID: s("tenant_id"), URL: s("url"), Description: s("description"), EventTypes: s("event_types"), Format: s("format"),
		Secret: s("secret"), PrevSecret: s("prev_secret"), Status: s("status"), DisabledReason: s("disabled_reason"),
		PrevUntil: field.Col[*time.Time](t, "prev_until"), FailingSince: field.Col[*time.Time](t, "failing_since"),
		CreatedAt: field.Col[time.Time](t, "created_at"), UpdatedAt: field.Col[time.Time](t, "updated_at"),
	}
}

func (s *Store) CreateEndpoint(ctx context.Context, e *webhooks.Endpoint) error {
	_, err := s.endpoints.Insert(ctx, rowOfEndpoint(e))
	return err
}

func (s *Store) EndpointByID(ctx context.Context, id string) (*webhooks.Endpoint, error) {
	if !validID(id) {
		return nil, webhooks.ErrRecordNotFound
	}
	r, err := s.endpoints.FindOne(ctx, s.endpoints.Query().Where(s.e.ID.Eq(id)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.endpoint(), nil
}

func (s *Store) Endpoints(ctx context.Context, tenantID string) ([]*webhooks.Endpoint, error) {
	rows, err := s.endpoints.Find(ctx, s.endpoints.Query().Where(s.e.TenantID.Eq(tenantID)).
		OrderBy(s.e.CreatedAt.OrderAsc(), s.e.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]*webhooks.Endpoint, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].endpoint())
	}
	return out, nil
}

func (s *Store) UpdateEndpoint(ctx context.Context, e *webhooks.Endpoint) error {
	if !validID(e.ID) {
		return webhooks.ErrRecordNotFound
	}
	r := rowOfEndpoint(e)
	n, err := s.endpoints.UpdateWhere(ctx, s.endpoints.Query().Where(s.e.ID.Eq(e.ID)),
		s.e.URL.Set(r.URL), s.e.Description.Set(r.Description), s.e.EventTypes.Set(r.EventTypes), s.e.Format.Set(r.Format), s.e.Secret.Set(r.Secret),
		s.e.PrevSecret.Set(r.PrevSecret), s.e.PrevUntil.Set(r.PrevUntil), s.e.Status.Set(r.Status),
		s.e.DisabledReason.Set(r.DisabledReason), s.e.FailingSince.Set(r.FailingSince), s.e.UpdatedAt.Set(r.UpdatedAt))
	if err != nil {
		return err
	}
	if n == 0 {
		return webhooks.ErrRecordNotFound
	}
	return nil
}

func (s *Store) DeleteEndpoint(ctx context.Context, id string) error {
	if !validID(id) {
		return webhooks.ErrRecordNotFound
	}
	return s.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.attempts.DeleteWhere(ctx, s.attempts.Query().Where(s.a.EndpointID.Eq(id))); err != nil {
			return err
		}
		if _, err := s.deliveries.DeleteWhere(ctx, s.deliveries.Query().Where(s.d.EndpointID.Eq(id))); err != nil {
			return err
		}
		n, err := s.endpoints.DeleteWhere(ctx, s.endpoints.Query().Where(s.e.ID.Eq(id)))
		if err != nil {
			return err
		}
		if n == 0 {
			return webhooks.ErrRecordNotFound
		}
		return nil
	})
}

func (s *Store) endpointExists(ctx context.Context, id string) (bool, error) {
	n, err := s.endpoints.Count(ctx, s.endpoints.Query().Where(s.e.ID.Eq(id)))
	return n > 0, err
}

func (s *Store) SetEndpointFailing(ctx context.Context, id string, since *time.Time) error {
	if !validID(id) {
		return webhooks.ErrRecordNotFound
	}
	q := s.endpoints.Query().Where(s.e.ID.Eq(id))
	if since != nil {
		q = q.Where(s.e.FailingSince.IsNull())
	}
	n, err := s.endpoints.UpdateWhere(ctx, q, s.e.FailingSince.Set(utcPtr(since)))
	if err != nil || n > 0 {
		return err
	}
	if ok, err := s.endpointExists(ctx, id); err != nil || !ok {
		if err == nil {
			err = webhooks.ErrRecordNotFound
		}
		return err
	}
	return nil
}

func (s *Store) DisableEndpoint(ctx context.Context, id, reason string, now time.Time) (bool, error) {
	if !validID(id) {
		return false, webhooks.ErrRecordNotFound
	}
	n, err := s.endpoints.UpdateWhere(ctx, s.endpoints.Query().Where(s.e.ID.Eq(id)).Where(s.e.Status.Eq(string(webhooks.EndpointActive))),
		s.e.Status.Set(string(webhooks.EndpointDisabled)), s.e.DisabledReason.Set(reason), s.e.UpdatedAt.Set(utc(now)))
	if err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}
	ok, err := s.endpointExists(ctx, id)
	if err == nil && !ok {
		err = webhooks.ErrRecordNotFound
	}
	return false, err
}

// --- messages and deliveries ---

type messageRow struct {
	ID             string    `db:"id"`
	TenantID       string    `db:"tenant_id"`
	EventType      string    `db:"event_type"`
	Payload        string    `db:"payload"`
	IdempotencyKey *string   `db:"idempotency_key"`
	CreatedAt      time.Time `db:"created_at"`
}

func (r *messageRow) message() *webhooks.Message {
	m := &webhooks.Message{ID: r.ID, TenantID: r.TenantID, EventType: r.EventType, Payload: json.RawMessage(r.Payload), CreatedAt: utc(r.CreatedAt)}
	if r.IdempotencyKey != nil {
		m.IdempotencyKey = *r.IdempotencyKey
	}
	return m
}

type messageCols struct {
	ID, TenantID, EventType, Key field.Field[string]
	CreatedAt                    field.Field[time.Time]
}

func newMessageCols(t string) messageCols {
	return messageCols{
		ID: field.Col[string](t, "id"), TenantID: field.Col[string](t, "tenant_id"), EventType: field.Col[string](t, "event_type"),
		Key: field.Col[string](t, "idempotency_key"), CreatedAt: field.Col[time.Time](t, "created_at"),
	}
}

type deliveryRow struct {
	ID         nitrouuid.UUID `db:"id"`
	MessageID  string         `db:"message_id"`
	EndpointID nitrouuid.UUID `db:"endpoint_id"`
	TenantID   string         `db:"tenant_id"`
	Status     string         `db:"status"`
	Attempts   int            `db:"attempts"`
	NextAt     time.Time      `db:"next_at"`
	LeaseOwner string         `db:"lease_owner"`
	LeaseUntil *time.Time     `db:"lease_until"`
	LastStatus int            `db:"last_status"`
	CreatedAt  time.Time      `db:"created_at"`
	UpdatedAt  time.Time      `db:"updated_at"`
}

func (r *deliveryRow) delivery() *webhooks.Delivery {
	return &webhooks.Delivery{
		ID: r.ID.String(), MessageID: r.MessageID, EndpointID: r.EndpointID.String(), TenantID: r.TenantID,
		Status: webhooks.DeliveryStatus(r.Status), Attempts: r.Attempts, NextAt: utc(r.NextAt), LeaseOwner: r.LeaseOwner,
		LeaseUntil: utcPtr(r.LeaseUntil), LastStatus: r.LastStatus, CreatedAt: utc(r.CreatedAt), UpdatedAt: utc(r.UpdatedAt),
	}
}

type deliveryCols struct {
	ID, MessageID, EndpointID, TenantID, Status, LeaseOwner field.Field[string]
	Attempts, LastStatus                                    field.Field[int]
	NextAt, CreatedAt, UpdatedAt                            field.Field[time.Time]
	LeaseUntil                                              field.Field[*time.Time]
}

func newDeliveryCols(t string) deliveryCols {
	s := func(c string) field.Field[string] { return field.Col[string](t, c) }
	return deliveryCols{
		ID: s("id"), MessageID: s("message_id"), EndpointID: s("endpoint_id"), TenantID: s("tenant_id"), Status: s("status"),
		LeaseOwner: s("lease_owner"), Attempts: field.Col[int](t, "attempts"), LastStatus: field.Col[int](t, "last_status"),
		NextAt: field.Col[time.Time](t, "next_at"), CreatedAt: field.Col[time.Time](t, "created_at"),
		UpdatedAt: field.Col[time.Time](t, "updated_at"), LeaseUntil: field.Col[*time.Time](t, "lease_until"),
	}
}

func (s *Store) CreateMessage(ctx context.Context, m *webhooks.Message, deliveries []*webhooks.Delivery) error {
	return s.InTx(ctx, func(ctx context.Context) error {
		row := &messageRow{ID: m.ID, TenantID: m.TenantID, EventType: m.EventType, Payload: string(m.Payload), CreatedAt: utc(m.CreatedAt)}
		if m.IdempotencyKey != "" {
			k := m.IdempotencyKey
			row.IdempotencyKey = &k
			n, err := s.messages.Count(ctx, s.messages.Query().Where(s.m.TenantID.Eq(m.TenantID)).Where(s.m.Key.Eq(k)))
			if err != nil {
				return err
			}
			if n > 0 {
				return webhooks.ErrDuplicateKey
			}
		}
		if _, err := s.messages.Insert(ctx, row); err != nil {
			if uniqueViolation(err) {
				return webhooks.ErrDuplicateKey
			}
			return err
		}
		for _, d := range deliveries {
			if _, err := s.deliveries.Insert(ctx, &deliveryRow{
				ID: uid(d.ID), MessageID: d.MessageID, EndpointID: uid(d.EndpointID), TenantID: d.TenantID, Status: string(d.Status),
				Attempts: d.Attempts, NextAt: utc(d.NextAt), LeaseOwner: d.LeaseOwner, LeaseUntil: utcPtr(d.LeaseUntil),
				LastStatus: d.LastStatus, CreatedAt: utc(d.CreatedAt), UpdatedAt: utc(d.UpdatedAt),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) MessageByID(ctx context.Context, id string) (*webhooks.Message, error) {
	r, err := s.messages.FindOne(ctx, s.messages.Query().Where(s.m.ID.Eq(id)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.message(), nil
}

func (s *Store) MessageByKey(ctx context.Context, tenantID, key string) (*webhooks.Message, error) {
	r, err := s.messages.FindOne(ctx, s.messages.Query().Where(s.m.TenantID.Eq(tenantID)).Where(s.m.Key.Eq(key)))
	if err != nil {
		return nil, notFound(err)
	}
	return r.message(), nil
}

func (s *Store) Messages(ctx context.Context, q webhooks.MessageQuery) ([]*webhooks.Message, error) {
	if q.EndpointID != "" {
		return s.messagesTo(ctx, q)
	}
	qq := s.messages.Query().Where(s.m.TenantID.Eq(q.TenantID))
	if q.EventType != "" {
		qq = qq.Where(s.m.EventType.Eq(q.EventType))
	}
	if !q.Since.IsZero() {
		qq = qq.Where(s.m.CreatedAt.Gte(utc(q.Since)))
	}
	if q.AfterID != "" {
		at := utc(q.AfterAt)
		qq = qq.Where(s.m.CreatedAt.Lt(at).Or(s.m.CreatedAt.Eq(at).And(s.m.ID.Lt(q.AfterID))))
	}
	qq = qq.OrderBy(s.m.CreatedAt.OrderDesc(), s.m.ID.OrderDesc())
	if q.Limit > 0 {
		qq = qq.Take(q.Limit)
	}
	rows, err := s.messages.Find(ctx, qq)
	if err != nil {
		return nil, err
	}
	out := make([]*webhooks.Message, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].message())
	}
	return out, nil
}

// messagesTo pages through an endpoint's deliveries (created with their
// message, so the cursor is the same) and loads their messages.
func (s *Store) messagesTo(ctx context.Context, q webhooks.MessageQuery) ([]*webhooks.Message, error) {
	out := []*webhooks.Message{}
	afterAt, afterID := q.AfterAt, q.AfterID
	batch := max(q.Limit, 50)
	for {
		dq := s.deliveries.Query().Where(s.d.TenantID.Eq(q.TenantID)).Where(s.d.EndpointID.Eq(q.EndpointID))
		if !q.Since.IsZero() {
			dq = dq.Where(s.d.CreatedAt.Gte(utc(q.Since)))
		}
		if afterID != "" {
			at := utc(afterAt)
			dq = dq.Where(s.d.CreatedAt.Lt(at).Or(s.d.CreatedAt.Eq(at).And(s.d.MessageID.Lt(afterID))))
		}
		rows, err := s.deliveries.Find(ctx, dq.OrderBy(s.d.CreatedAt.OrderDesc(), s.d.MessageID.OrderDesc()).Take(batch))
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return out, nil
		}
		ids := make([]string, len(rows))
		for i := range rows {
			ids[i] = rows[i].MessageID
		}
		msgs, err := s.messages.Find(ctx, s.messages.Query().Where(s.m.TenantID.Eq(q.TenantID)).Where(s.m.ID.In(ids...)))
		if err != nil {
			return nil, err
		}
		byID := make(map[string]*webhooks.Message, len(msgs))
		for i := range msgs {
			byID[msgs[i].ID] = msgs[i].message()
		}
		for i := range rows {
			m := byID[rows[i].MessageID]
			if m == nil || (q.EventType != "" && m.EventType != q.EventType) {
				continue
			}
			out = append(out, m)
			if q.Limit > 0 && len(out) == q.Limit {
				return out, nil
			}
		}
		if len(rows) < batch {
			return out, nil
		}
		afterAt, afterID = rows[len(rows)-1].CreatedAt, rows[len(rows)-1].MessageID
	}
}

func (s *Store) Deliveries(ctx context.Context, messageID string) ([]*webhooks.Delivery, error) {
	rows, err := s.deliveries.Find(ctx, s.deliveries.Query().Where(s.d.MessageID.Eq(messageID)).OrderBy(s.d.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]*webhooks.Delivery, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].delivery())
	}
	return out, nil
}

// ClaimDeliveries reads due candidates, then leases each with an UPDATE
// that only succeeds while the row is still pending and free: concurrent
// claimers (other replicas) get zero rows for the ones already taken.
func (s *Store) ClaimDeliveries(ctx context.Context, owner string, now, leaseUntil time.Time, limit int) ([]*webhooks.Delivery, error) {
	now, leaseUntil = utc(now), utc(leaseUntil)
	free := s.d.LeaseUntil.IsNull().Or(s.d.LeaseUntil.Lte(&now))
	due := s.deliveries.Query().Where(s.d.Status.Eq(string(webhooks.DeliveryPending))).Where(s.d.NextAt.Lte(now)).Where(free)
	rows, err := s.deliveries.Find(ctx, due.OrderBy(s.d.NextAt.OrderAsc(), s.d.ID.OrderAsc()).Take(limit*4))
	if err != nil {
		return nil, err
	}
	var out []*webhooks.Delivery
	for i := range rows {
		if len(out) >= limit {
			break
		}
		r := &rows[i]
		n, err := s.deliveries.UpdateWhere(ctx,
			s.deliveries.Query().Where(s.d.ID.Eq(r.ID.String())).Where(s.d.Status.Eq(string(webhooks.DeliveryPending))).Where(free),
			s.d.LeaseOwner.Set(owner), s.d.LeaseUntil.Set(&leaseUntil))
		if err != nil {
			return out, err
		}
		if n == 1 {
			r.LeaseOwner, r.LeaseUntil = owner, &leaseUntil
			out = append(out, r.delivery())
		}
	}
	return out, nil
}

func (s *Store) FinishDelivery(ctx context.Context, id, owner string, f webhooks.Finish) error {
	if !validID(id) {
		return webhooks.ErrLeaseLost
	}
	return s.InTx(ctx, func(ctx context.Context) error {
		var noLease *time.Time
		q := s.deliveries.Query().Where(s.d.ID.Eq(id)).Where(s.d.LeaseOwner.Eq(owner)).Where(s.d.LeaseUntil.IsNotNull())
		assign := []expr.Assignment{
			s.d.Status.Set(string(f.Status)), s.d.Attempts.Set(f.Attempts), s.d.LastStatus.Set(f.LastStatus),
			s.d.LeaseOwner.Set(""), s.d.LeaseUntil.Set(noLease),
		}
		if !f.NextAt.IsZero() {
			assign = append(assign, s.d.NextAt.Set(utc(f.NextAt)))
		}
		if f.Attempt != nil {
			assign = append(assign, s.d.UpdatedAt.Set(utc(f.Attempt.At)))
		}
		n, err := s.deliveries.UpdateWhere(ctx, q, assign...)
		if err != nil {
			return err
		}
		if n == 0 {
			return webhooks.ErrLeaseLost
		}
		if a := f.Attempt; a != nil {
			_, err = s.attempts.Insert(ctx, &attemptRow{
				ID: uid(a.ID), DeliveryID: uid(a.DeliveryID), MessageID: a.MessageID, EndpointID: uid(a.EndpointID), At: utc(a.At),
				StatusCode: a.StatusCode, LatencyMS: a.LatencyMS, Response: a.Response, Error: a.Error,
			})
		}
		return err
	})
}

func (s *Store) Requeue(ctx context.Context, q webhooks.RequeueQuery, now time.Time) (int, error) {
	qq := s.deliveries.Query().Where(s.d.TenantID.Eq(q.TenantID))
	if q.FailedOnly {
		qq = qq.Where(s.d.Status.Eq(string(webhooks.DeliveryFailed)))
	} else {
		qq = qq.Where(s.d.Status.In(string(webhooks.DeliveryFailed), string(webhooks.DeliverySucceeded)))
	}
	if q.MessageID != "" {
		qq = qq.Where(s.d.MessageID.Eq(q.MessageID))
	}
	if q.EndpointID != "" {
		if !validID(q.EndpointID) {
			return 0, nil
		}
		qq = qq.Where(s.d.EndpointID.Eq(q.EndpointID))
	}
	if !q.Since.IsZero() {
		qq = qq.Where(s.d.CreatedAt.Gte(utc(q.Since)))
	}
	var noLease *time.Time
	n, err := s.deliveries.UpdateWhere(ctx, qq, s.d.Status.Set(string(webhooks.DeliveryPending)), s.d.Attempts.Set(0),
		s.d.NextAt.Set(utc(now)), s.d.LeaseOwner.Set(""), s.d.LeaseUntil.Set(noLease), s.d.UpdatedAt.Set(utc(now)))
	return int(n), err
}

func (s *Store) Pending(ctx context.Context) (int, error) {
	n, err := s.deliveries.Count(ctx, s.deliveries.Query().Where(s.d.Status.Eq(string(webhooks.DeliveryPending))))
	return int(n), err
}

// --- attempts ---

type attemptRow struct {
	ID         nitrouuid.UUID `db:"id"`
	DeliveryID nitrouuid.UUID `db:"delivery_id"`
	MessageID  string         `db:"message_id"`
	EndpointID nitrouuid.UUID `db:"endpoint_id"`
	At         time.Time      `db:"at"`
	StatusCode int            `db:"status_code"`
	LatencyMS  int64          `db:"latency_ms"`
	Response   string         `db:"response"`
	Error      string         `db:"error"`
}

type attemptCols struct {
	ID, MessageID, EndpointID field.Field[string]
	At                        field.Field[time.Time]
}

func newAttemptCols(t string) attemptCols {
	return attemptCols{ID: field.Col[string](t, "id"), MessageID: field.Col[string](t, "message_id"),
		EndpointID: field.Col[string](t, "endpoint_id"), At: field.Col[time.Time](t, "at")}
}

func (s *Store) Attempts(ctx context.Context, messageID string) ([]*webhooks.Attempt, error) {
	rows, err := s.attempts.Find(ctx, s.attempts.Query().Where(s.a.MessageID.Eq(messageID)).OrderBy(s.a.At.OrderAsc(), s.a.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	out := make([]*webhooks.Attempt, 0, len(rows))
	for _, r := range rows {
		out = append(out, &webhooks.Attempt{
			ID: r.ID.String(), DeliveryID: r.DeliveryID.String(), MessageID: r.MessageID, EndpointID: r.EndpointID.String(),
			At: utc(r.At), StatusCode: r.StatusCode, LatencyMS: r.LatencyMS, Response: r.Response, Error: r.Error,
		})
	}
	return out, nil
}

// --- retention and inbound ids ---

type seenRow struct {
	Key       string    `db:"key"`
	ExpiresAt time.Time `db:"expires_at"`
}

type seenCols struct {
	Key       field.Field[string]
	ExpiresAt field.Field[time.Time]
}

func newSeenCols(t string) seenCols {
	return seenCols{Key: field.Col[string](t, "key"), ExpiresAt: field.Col[time.Time](t, "expires_at")}
}

// purgeBatch bounds the ids deleted per statement.
const purgeBatch = 500

func (s *Store) Purge(ctx context.Context, before, now time.Time) (int, error) {
	total := 0
	for {
		rows, err := s.messages.Find(ctx, s.messages.Query().Where(s.m.CreatedAt.Lt(utc(before))).OrderBy(s.m.CreatedAt.OrderAsc()).Take(purgeBatch))
		if err != nil || len(rows) == 0 {
			if err == nil {
				_, err = s.seen.DeleteWhere(ctx, s.seen.Query().Where(s.s.ExpiresAt.Lte(utc(now))))
			}
			return total, err
		}
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		err = s.InTx(ctx, func(ctx context.Context) error {
			if _, err := s.attempts.DeleteWhere(ctx, s.attempts.Query().Where(s.a.MessageID.In(ids...))); err != nil {
				return err
			}
			if _, err := s.deliveries.DeleteWhere(ctx, s.deliveries.Query().Where(s.d.MessageID.In(ids...))); err != nil {
				return err
			}
			_, err := s.messages.DeleteWhere(ctx, s.messages.Query().Where(s.m.ID.In(ids...)))
			return err
		})
		if err != nil {
			return total, err
		}
		total += len(ids)
		if len(rows) < purgeBatch {
			_, err = s.seen.DeleteWhere(ctx, s.seen.Query().Where(s.s.ExpiresAt.Lte(utc(now))))
			return total, err
		}
	}
}

// Remember deletes an expired row of key, then inserts it: the unique key
// lets one concurrent caller win.
func (s *Store) Remember(ctx context.Context, key string, expires, now time.Time) (bool, error) {
	if _, err := s.seen.DeleteWhere(ctx, s.seen.Query().Where(s.s.Key.Eq(key)).Where(s.s.ExpiresAt.Lte(utc(now)))); err != nil {
		return false, err
	}
	n, err := s.seen.Count(ctx, s.seen.Query().Where(s.s.Key.Eq(key)))
	if err != nil || n > 0 {
		return false, err
	}
	if _, err := s.seen.Insert(ctx, &seenRow{Key: key, ExpiresAt: utc(expires)}); err != nil {
		if uniqueViolation(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
