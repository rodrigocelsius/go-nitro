// Package sqlstore is the production billing.Store: BLinq over Postgres or
// SQLite (data/adapter/sql), joining the database's ambient transactions,
// with goose migrations embedded.
//
//	db, _ := sqladapter.OpenEnv(ctx)
//	_ = sqlstore.Migrate(ctx, db)
//	b, _ := billing.New(cfg, billing.WithStore(sqlstore.New(db)), …)
//
// Changes made by billing inside the app's db.InTx commit or roll back with
// the app's own. Invoices are claimed, coupons redeemed and leases taken
// with conditional statements, so any number of replicas can run.
package sqlstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/blinq/v3/field"
	pgxadapter "github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v3"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
)

// DefaultPrefix of the billing tables.
const DefaultPrefix = "bil_"

type options struct{ prefix string }

// Option customizes New and Migrate.
type Option func(*options)

// WithPrefix changes the table prefix (default "bil_"); use the same in Migrate.
func WithPrefix(p string) Option { return func(o *options) { o.prefix = p } }

// Store implements billing.Store on a SQL database.
type Store struct {
	db       *sqladapter.DB
	pg       bool
	p        string
	cust     *sqladapter.Store[customerRow]
	prices   *sqladapter.Store[priceRow]
	subs     *sqladapter.Store[subRow]
	charges  *sqladapter.Store[chargeRow]
	coupons  *sqladapter.Store[couponRow]
	credits  *sqladapter.Store[creditRow]
	invoices *sqladapter.Store[invoiceRow]
	events   *sqladapter.Store[eventRow]
	cc       customerCols
	pc       priceCols
	sc       subCols
	gc       chargeCols
	kc       couponCols
	rc       creditCols
	ic       invoiceCols
	ec       eventCols
}

var _ billing.Store = (*Store)(nil)

// New returns a Store on db. Run Migrate (or the app's migrations) first.
func New(db *sqladapter.DB, opts ...Option) *Store {
	o := options{prefix: DefaultPrefix}
	for _, fn := range opts {
		fn(&o)
	}
	p := o.prefix
	return &Store{
		db: db, pg: db.Driver == sqladapter.DriverPostgres, p: p,
		cust:     sqladapter.StoreOf[customerRow](db, p+"customers"),
		prices:   sqladapter.StoreOf[priceRow](db, p+"prices"),
		subs:     sqladapter.StoreOf[subRow](db, p+"subscriptions"),
		charges:  sqladapter.StoreOf[chargeRow](db, p+"charges"),
		coupons:  sqladapter.StoreOf[couponRow](db, p+"coupons"),
		credits:  sqladapter.StoreOf[creditRow](db, p+"credits"),
		invoices: sqladapter.StoreOf[invoiceRow](db, p+"invoices"),
		events:   sqladapter.StoreOf[eventRow](db, p+"events"),
		cc:       newCustomerCols(p + "customers"),
		pc:       newPriceCols(p + "prices"),
		sc:       newSubCols(p + "subscriptions"),
		gc:       newChargeCols(p + "charges"),
		kc:       newCouponCols(p + "coupons"),
		rc:       newCreditCols(p + "credits"),
		ic:       newInvoiceCols(p + "invoices"),
		ec:       newEventCols(p + "events"),
	}
}

// InTx implements billing.Store with the database's ambient transaction.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.db.InTx(ctx, fn)
}

// LockOwner writes the customer row (owner_id = owner_id): Postgres holds
// the row lock until the transaction ends; SQLite takes its write lock.
func (s *Store) LockOwner(ctx context.Context, ownerID string) error {
	_, err := s.cust.UpdateWhere(ctx, s.cust.Query().Where(s.cc.OwnerID.Eq(ownerID)), s.cc.OwnerID.Set(ownerID))
	return err
}

// sql rewrites ? placeholders for Postgres and the {P} table prefix.
func (s *Store) sql(q string) string {
	q = strings.ReplaceAll(q, "{P}", s.p)
	if !s.pg {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (s *Store) exec(ctx context.Context, op, q string, args ...any) (int64, error) {
	return s.db.Gateway().Exec(ctx, op, s.sql(q), args)
}

func notFound(err error) error {
	if errors.Is(err, pgxadapter.ErrNotFound) {
		return billing.ErrNotFound
	}
	return err
}

func utc(t time.Time) time.Time { return t.UTC() }

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func encode(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func decode[T any](data string) (*T, error) {
	var v T
	if err := json.Unmarshal([]byte(data), &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func decodeAll[R any, T any](rows []R, data func(*R) string, fix func(*R, *T)) ([]*T, error) {
	out := make([]*T, 0, len(rows))
	for i := range rows {
		v, err := decode[T](data(&rows[i]))
		if err != nil {
			return nil, err
		}
		if fix != nil {
			fix(&rows[i], v)
		}
		out = append(out, v)
	}
	return out, nil
}

func str(t, c string) field.Field[string]     { return field.Col[string](t, c) }
func ts(t, c string) field.Field[time.Time]   { return field.Col[time.Time](t, c) }
func tsp(t, c string) field.Field[*time.Time] { return field.Col[*time.Time](t, c) }

// ── customers ──

type customerRow struct {
	ID         string    `db:"id"`
	OwnerID    string    `db:"owner_id"`
	Status     string    `db:"status"`
	Provider   string    `db:"provider"`
	ProviderID string    `db:"provider_id"`
	CreatedAt  time.Time `db:"created_at"`
	Data       string    `db:"data"`
}

type customerCols struct {
	ID, OwnerID, Status, Provider, ProviderID, Data field.Field[string]
	CreatedAt                                       field.Field[time.Time]
}

func newCustomerCols(t string) customerCols {
	return customerCols{str(t, "id"), str(t, "owner_id"), str(t, "status"), str(t, "provider"), str(t, "provider_id"), str(t, "data"), ts(t, "created_at")}
}

func (s *Store) CreateCustomer(ctx context.Context, c *billing.Customer) error {
	return s.InTx(ctx, func(ctx context.Context) error {
		n, err := s.cust.Count(ctx, s.cust.Query().Where(s.cc.OwnerID.Eq(c.OwnerID)))
		if err != nil {
			return err
		}
		if n > 0 {
			return billing.ErrConflict.With("the owner already has a customer")
		}
		_, err = s.cust.Insert(ctx, &customerRow{c.ID, c.OwnerID, c.Status, c.Provider, c.ProviderID, utc(c.CreatedAt), encode(c)})
		return err
	})
}

func (s *Store) UpdateCustomer(ctx context.Context, c *billing.Customer) error {
	n, err := s.cust.UpdateWhere(ctx, s.cust.Query().Where(s.cc.ID.Eq(c.ID)), s.cc.Status.Set(c.Status), s.cc.Provider.Set(c.Provider),
		s.cc.ProviderID.Set(c.ProviderID), s.cc.Data.Set(encode(c)))
	if err == nil && n == 0 {
		return billing.ErrNotFound
	}
	return err
}

func (s *Store) customer(ctx context.Context, p field.Pred) (*billing.Customer, error) {
	r, err := s.cust.FindOne(ctx, s.cust.Query().Where(p))
	if err != nil {
		return nil, notFound(err)
	}
	c, err := decode[billing.Customer](r.Data)
	if err == nil {
		fixCustomer(r, c)
	}
	return c, err
}

// Fields the API's JSON hides are kept in their columns.
func fixCustomer(r *customerRow, c *billing.Customer) { c.ProviderID = r.ProviderID }
func fixSub(r *subRow, sub *billing.Subscription)     { sub.TrialNoticeSent = r.TrialNotice == 1 }

func (s *Store) Customer(ctx context.Context, id string) (*billing.Customer, error) {
	return s.customer(ctx, s.cc.ID.Eq(id))
}

func (s *Store) CustomerByOwner(ctx context.Context, ownerID string) (*billing.Customer, error) {
	return s.customer(ctx, s.cc.OwnerID.Eq(ownerID))
}

func (s *Store) CustomerByProvider(ctx context.Context, provider, providerID string) (*billing.Customer, error) {
	if providerID == "" {
		return nil, billing.ErrNotFound
	}
	return s.customer(ctx, s.cc.Provider.Eq(provider).And(s.cc.ProviderID.Eq(providerID)))
}

func (s *Store) Customers(ctx context.Context, status, after string, limit int) ([]*billing.Customer, error) {
	q := s.cust.Query()
	if status != "" {
		q = q.Where(s.cc.Status.Eq(status))
	}
	if after != "" {
		cur, err := s.cust.FindOne(ctx, s.cust.Query().Where(s.cc.ID.Eq(after)))
		if err != nil {
			return []*billing.Customer{}, nil
		}
		at := utc(cur.CreatedAt)
		q = q.Where(s.cc.CreatedAt.Gt(at).Or(s.cc.CreatedAt.Eq(at).And(s.cc.ID.Gt(after))))
	}
	rows, err := s.cust.Find(ctx, q.OrderBy(s.cc.CreatedAt.OrderAsc(), s.cc.ID.OrderAsc()).Take(limit))
	if err != nil {
		return nil, err
	}
	return decodeAll[customerRow, billing.Customer](rows, func(r *customerRow) string { return r.Data }, fixCustomer)
}

// ── prices ──

type priceRow struct {
	ID        string    `db:"id"`
	Key       string    `db:"price_key"`
	Currency  string    `db:"currency"`
	Active    int       `db:"active"`
	CreatedAt time.Time `db:"created_at"`
	Data      string    `db:"data"`
}

type priceCols struct {
	ID, Key, Currency, Data field.Field[string]
	Active                  field.Field[int]
	CreatedAt               field.Field[time.Time]
}

func newPriceCols(t string) priceCols {
	return priceCols{str(t, "id"), str(t, "price_key"), str(t, "currency"), str(t, "data"), field.Col[int](t, "active"), ts(t, "created_at")}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) CreatePrice(ctx context.Context, p *billing.Price) error {
	_, err := s.prices.Insert(ctx, &priceRow{p.ID, p.Key, string(p.Currency), b2i(p.Active), utc(p.CreatedAt), encode(p)})
	return err
}

func (s *Store) UpdatePrice(ctx context.Context, p *billing.Price) error {
	n, err := s.prices.UpdateWhere(ctx, s.prices.Query().Where(s.pc.ID.Eq(p.ID)), s.pc.Active.Set(b2i(p.Active)), s.pc.Data.Set(encode(p)))
	if err == nil && n == 0 {
		return billing.ErrNotFound
	}
	return err
}

func (s *Store) Price(ctx context.Context, id string) (*billing.Price, error) {
	r, err := s.prices.FindOne(ctx, s.prices.Query().Where(s.pc.ID.Eq(id)))
	if err != nil {
		return nil, notFound(err)
	}
	return decode[billing.Price](r.Data)
}

func (s *Store) PriceByKey(ctx context.Context, key string, cur billing.Currency) (*billing.Price, error) {
	r, err := s.prices.FindOne(ctx, s.prices.Query().Where(s.pc.Key.Eq(key)).Where(s.pc.Currency.Eq(string(cur))).
		Where(s.pc.Active.Eq(1)).OrderBy(s.pc.CreatedAt.OrderDesc()))
	if err != nil {
		return nil, notFound(err)
	}
	return decode[billing.Price](r.Data)
}

func (s *Store) Prices(ctx context.Context, activeOnly bool) ([]*billing.Price, error) {
	q := s.prices.Query()
	if activeOnly {
		q = q.Where(s.pc.Active.Eq(1))
	}
	rows, err := s.prices.Find(ctx, q.OrderBy(s.pc.CreatedAt.OrderAsc(), s.pc.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	return decodeAll[priceRow, billing.Price](rows, func(r *priceRow) string { return r.Data }, nil)
}

// ── subscriptions ──

type subRow struct {
	ID          string     `db:"id"`
	CustomerID  string     `db:"customer_id"`
	Status      string     `db:"status"`
	PeriodEnd   time.Time  `db:"period_end"`
	TrialEnd    *time.Time `db:"trial_end"`
	TrialNotice int        `db:"trial_notice"`
	Live        *string    `db:"live"`
	CreatedAt   time.Time  `db:"created_at"`
	Data        string     `db:"data"`
}

type subCols struct {
	ID, CustomerID, Status, Data field.Field[string]
	Live                         field.Field[*string]
	PeriodEnd, CreatedAt         field.Field[time.Time]
	TrialEnd                     field.Field[*time.Time]
	TrialNotice                  field.Field[int]
}

func newSubCols(t string) subCols {
	return subCols{str(t, "id"), str(t, "customer_id"), str(t, "status"), str(t, "data"), field.Col[*string](t, "live"),
		ts(t, "period_end"), ts(t, "created_at"), tsp(t, "trial_end"), field.Col[int](t, "trial_notice")}
}

func live(sub *billing.Subscription) *string {
	if sub.Status == billing.SubCanceled {
		return nil
	}
	c := sub.CustomerID
	return &c
}

func (s *Store) CreateSubscription(ctx context.Context, sub *billing.Subscription) error {
	return s.InTx(ctx, func(ctx context.Context) error {
		n, err := s.subs.Count(ctx, s.subs.Query().Where(s.sc.CustomerID.Eq(sub.CustomerID)).Where(s.sc.Status.Neq(billing.SubCanceled)))
		if err != nil {
			return err
		}
		if n > 0 {
			return billing.ErrConflict.With("the customer already has a subscription")
		}
		_, err = s.subs.Insert(ctx, &subRow{sub.ID, sub.CustomerID, sub.Status, utc(sub.PeriodEnd), utcPtr(sub.TrialEnd),
			b2i(sub.TrialNoticeSent), live(sub), utc(sub.CreatedAt), encode(sub)})
		return err
	})
}

func (s *Store) UpdateSubscription(ctx context.Context, sub *billing.Subscription) error {
	n, err := s.subs.UpdateWhere(ctx, s.subs.Query().Where(s.sc.ID.Eq(sub.ID)), s.sc.Status.Set(sub.Status),
		s.sc.PeriodEnd.Set(utc(sub.PeriodEnd)), s.sc.TrialEnd.Set(utcPtr(sub.TrialEnd)), s.sc.TrialNotice.Set(b2i(sub.TrialNoticeSent)),
		s.sc.Live.Set(live(sub)), s.sc.Data.Set(encode(sub)))
	if err == nil && n == 0 {
		return billing.ErrNotFound
	}
	return err
}

func (s *Store) findSubs(ctx context.Context, rowsErr func() ([]subRow, error)) ([]*billing.Subscription, error) {
	rows, err := rowsErr()
	if err != nil {
		return nil, err
	}
	return decodeAll[subRow, billing.Subscription](rows, func(r *subRow) string { return r.Data }, fixSub)
}

func (s *Store) Subscription(ctx context.Context, id string) (*billing.Subscription, error) {
	r, err := s.subs.FindOne(ctx, s.subs.Query().Where(s.sc.ID.Eq(id)))
	if err != nil {
		return nil, notFound(err)
	}
	sub, err := decode[billing.Subscription](r.Data)
	if err == nil {
		fixSub(r, sub)
	}
	return sub, err
}

func (s *Store) Subscriptions(ctx context.Context, customerID string) ([]*billing.Subscription, error) {
	return s.findSubs(ctx, func() ([]subRow, error) {
		return s.subs.Find(ctx, s.subs.Query().Where(s.sc.CustomerID.Eq(customerID)).OrderBy(s.sc.CreatedAt.OrderDesc(), s.sc.ID.OrderDesc()))
	})
}

func (s *Store) CurrentSubscription(ctx context.Context, customerID string) (*billing.Subscription, error) {
	r, err := s.subs.FindOne(ctx, s.subs.Query().Where(s.sc.CustomerID.Eq(customerID)).Where(s.sc.Status.Neq(billing.SubCanceled)).
		OrderBy(s.sc.CreatedAt.OrderDesc()))
	if err != nil {
		return nil, notFound(err)
	}
	sub, err := decode[billing.Subscription](r.Data)
	if err == nil {
		fixSub(r, sub)
	}
	return sub, err
}

func (s *Store) DueSubscriptions(ctx context.Context, now time.Time, limit int) ([]*billing.Subscription, error) {
	return s.findSubs(ctx, func() ([]subRow, error) {
		return s.subs.Find(ctx, s.subs.Query().Where(s.sc.Status.Neq(billing.SubCanceled)).Where(s.sc.PeriodEnd.Lte(utc(now))).
			OrderBy(s.sc.PeriodEnd.OrderAsc(), s.sc.ID.OrderAsc()).Take(limit))
	})
}

func (s *Store) TrialsEnding(ctx context.Context, before time.Time, limit int) ([]*billing.Subscription, error) {
	b := utc(before)
	return s.findSubs(ctx, func() ([]subRow, error) {
		return s.subs.Find(ctx, s.subs.Query().Where(s.sc.Status.Eq(billing.SubTrialing)).Where(s.sc.TrialNotice.Eq(0)).
			Where(s.sc.TrialEnd.Lte(&b)).OrderBy(s.sc.PeriodEnd.OrderAsc(), s.sc.ID.OrderAsc()).Take(limit))
	})
}

// ── usage ──

func (s *Store) AddUsage(ctx context.Context, customerID, meter string, milli int64, at time.Time, key string) (bool, error) {
	n, err := s.exec(ctx, "insert", `INSERT INTO {P}usage (customer_id, idem_key, meter, milli, at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (customer_id, idem_key) DO NOTHING`, customerID, key, meter, milli, utc(at))
	return n == 1, err
}

func (s *Store) UsageBetween(ctx context.Context, customerID string, from, to time.Time) (billing.Usage, error) {
	rows, err := s.db.Gateway().Query(ctx, s.sql(`SELECT meter, CAST(SUM(milli) AS BIGINT) AS total FROM {P}usage
		WHERE customer_id = ? AND at >= ? AND at < ? GROUP BY meter`), []any{customerID, utc(from), utc(to)})
	if err != nil {
		return nil, err
	}
	u := billing.Usage{}
	for _, r := range rows {
		m, _ := r["meter"].(string)
		u[m] = toInt64(r["total"])
	}
	return u, nil
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int32:
		return int64(n)
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case []byte:
		i, _ := strconv.ParseInt(string(n), 10, 64)
		return i
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	}
	i, _ := strconv.ParseInt(strings.TrimSpace(fmt.Sprint(v)), 10, 64)
	return i
}

// ── charges ──

type chargeRow struct {
	ID         string    `db:"id"`
	CustomerID string    `db:"customer_id"`
	InvoiceID  string    `db:"invoice_id"`
	CreatedAt  time.Time `db:"created_at"`
	Data       string    `db:"data"`
}

type chargeCols struct {
	ID, CustomerID, InvoiceID, Data field.Field[string]
	CreatedAt                       field.Field[time.Time]
}

func newChargeCols(t string) chargeCols {
	return chargeCols{str(t, "id"), str(t, "customer_id"), str(t, "invoice_id"), str(t, "data"), ts(t, "created_at")}
}

func (s *Store) AddCharge(ctx context.Context, c *billing.Charge) error {
	_, err := s.charges.Insert(ctx, &chargeRow{c.ID, c.CustomerID, c.InvoiceID, utc(c.CreatedAt), encode(c)})
	return err
}

func (s *Store) PendingCharges(ctx context.Context, customerID string) ([]*billing.Charge, error) {
	rows, err := s.charges.Find(ctx, s.charges.Query().Where(s.gc.CustomerID.Eq(customerID)).Where(s.gc.InvoiceID.Eq("")).
		OrderBy(s.gc.CreatedAt.OrderAsc(), s.gc.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	return decodeAll[chargeRow, billing.Charge](rows, func(r *chargeRow) string { return r.Data }, nil)
}

func (s *Store) BillCharges(ctx context.Context, ids []string, invoiceID string) error {
	return s.InTx(ctx, func(ctx context.Context) error {
		for _, id := range ids {
			r, err := s.charges.FindOne(ctx, s.charges.Query().Where(s.gc.ID.Eq(id)))
			if err != nil {
				return notFound(err)
			}
			c, err := decode[billing.Charge](r.Data)
			if err != nil {
				return err
			}
			c.InvoiceID = invoiceID
			if _, err := s.charges.UpdateWhere(ctx, s.charges.Query().Where(s.gc.ID.Eq(id)), s.gc.InvoiceID.Set(invoiceID),
				s.gc.Data.Set(encode(c))); err != nil {
				return err
			}
		}
		return nil
	})
}

// ── coupons ──

type couponRow struct {
	ID             string    `db:"id"`
	Code           string    `db:"code"`
	Redemptions    int       `db:"redemptions"`
	MaxRedemptions int       `db:"max_redemptions"`
	CreatedAt      time.Time `db:"created_at"`
	Data           string    `db:"data"`
}

type couponCols struct {
	ID, Code, Data              field.Field[string]
	Redemptions, MaxRedemptions field.Field[int]
	CreatedAt                   field.Field[time.Time]
}

func newCouponCols(t string) couponCols {
	return couponCols{str(t, "id"), str(t, "code"), str(t, "data"), field.Col[int](t, "redemptions"), field.Col[int](t, "max_redemptions"), ts(t, "created_at")}
}

// The redemptions column is authoritative (RedeemCoupon increments it).
func fixCoupon(r *couponRow, c *billing.Coupon) { c.Redemptions = r.Redemptions }

func (s *Store) CreateCoupon(ctx context.Context, c *billing.Coupon) error {
	return s.InTx(ctx, func(ctx context.Context) error {
		n, err := s.coupons.Count(ctx, s.coupons.Query().Where(s.kc.Code.Eq(c.Code)))
		if err != nil {
			return err
		}
		if n > 0 {
			return billing.ErrConflict.With("the code " + c.Code + " exists")
		}
		_, err = s.coupons.Insert(ctx, &couponRow{c.ID, c.Code, c.Redemptions, c.MaxRedemptions, utc(c.CreatedAt), encode(c)})
		return err
	})
}

func (s *Store) UpdateCoupon(ctx context.Context, c *billing.Coupon) error {
	n, err := s.coupons.UpdateWhere(ctx, s.coupons.Query().Where(s.kc.ID.Eq(c.ID)), s.kc.MaxRedemptions.Set(c.MaxRedemptions),
		s.kc.Data.Set(encode(c)))
	if err == nil && n == 0 {
		return billing.ErrNotFound
	}
	return err
}

func (s *Store) coupon(ctx context.Context, p field.Pred) (*billing.Coupon, error) {
	r, err := s.coupons.FindOne(ctx, s.coupons.Query().Where(p))
	if err != nil {
		return nil, notFound(err)
	}
	c, err := decode[billing.Coupon](r.Data)
	if err == nil {
		fixCoupon(r, c)
	}
	return c, err
}

func (s *Store) Coupon(ctx context.Context, id string) (*billing.Coupon, error) {
	return s.coupon(ctx, s.kc.ID.Eq(id))
}

func (s *Store) CouponByCode(ctx context.Context, code string) (*billing.Coupon, error) {
	return s.coupon(ctx, s.kc.Code.Eq(code))
}

func (s *Store) Coupons(ctx context.Context) ([]*billing.Coupon, error) {
	rows, err := s.coupons.Find(ctx, s.coupons.Query().OrderBy(s.kc.CreatedAt.OrderAsc(), s.kc.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	return decodeAll[couponRow, billing.Coupon](rows, func(r *couponRow) string { return r.Data }, fixCoupon)
}

func (s *Store) RedeemCoupon(ctx context.Context, id string) error {
	n, err := s.exec(ctx, "update", `UPDATE {P}coupons SET redemptions = redemptions + 1
		WHERE id = ? AND (max_redemptions = 0 OR redemptions < max_redemptions)`, id)
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.Coupon(ctx, id); err != nil {
			return err
		}
		return billing.ErrState.With("the coupon was used up")
	}
	return nil
}

// ── credits ──

type creditRow struct {
	ID         string    `db:"id"`
	CustomerID string    `db:"customer_id"`
	CreatedAt  time.Time `db:"created_at"`
	Data       string    `db:"data"`
}

type creditCols struct {
	ID, CustomerID, Data field.Field[string]
	CreatedAt            field.Field[time.Time]
}

func newCreditCols(t string) creditCols {
	return creditCols{str(t, "id"), str(t, "customer_id"), str(t, "data"), ts(t, "created_at")}
}

func (s *Store) AddCredit(ctx context.Context, c *billing.Credit) error {
	_, err := s.credits.Insert(ctx, &creditRow{c.ID, c.CustomerID, utc(c.CreatedAt), encode(c)})
	return err
}

func (s *Store) UpdateCredit(ctx context.Context, c *billing.Credit) error {
	n, err := s.credits.UpdateWhere(ctx, s.credits.Query().Where(s.rc.ID.Eq(c.ID)), s.rc.Data.Set(encode(c)))
	if err == nil && n == 0 {
		return billing.ErrNotFound
	}
	return err
}

func (s *Store) Credits(ctx context.Context, customerID string) ([]*billing.Credit, error) {
	rows, err := s.credits.Find(ctx, s.credits.Query().Where(s.rc.CustomerID.Eq(customerID)).OrderBy(s.rc.CreatedAt.OrderAsc(), s.rc.ID.OrderAsc()))
	if err != nil {
		return nil, err
	}
	return decodeAll[creditRow, billing.Credit](rows, func(r *creditRow) string { return r.Data }, nil)
}

// ── invoices ──

type invoiceRow struct {
	ID            string     `db:"id"`
	Number        string     `db:"number"`
	CustomerID    string     `db:"customer_id"`
	PeriodKey     *string    `db:"period_key"`
	Status        string     `db:"status"`
	NextAttemptAt *time.Time `db:"next_attempt_at"`
	ProviderRef   string     `db:"provider_ref"`
	CreatedAt     time.Time  `db:"created_at"`
	Data          string     `db:"data"`
}

type invoiceCols struct {
	ID, Number, CustomerID, Status, ProviderRef, Data field.Field[string]
	PeriodKey                                         field.Field[*string]
	NextAttemptAt                                     field.Field[*time.Time]
	CreatedAt                                         field.Field[time.Time]
}

func newInvoiceCols(t string) invoiceCols {
	return invoiceCols{str(t, "id"), str(t, "number"), str(t, "customer_id"), str(t, "status"), str(t, "provider_ref"), str(t, "data"),
		field.Col[*string](t, "period_key"), tsp(t, "next_attempt_at"), ts(t, "created_at")}
}

// next_attempt_at is authoritative (ClaimInvoice moves it).
func fixInvoice(r *invoiceRow, inv *billing.Invoice) {
	inv.NextAttemptAt, inv.ProviderRef = utcPtr(r.NextAttemptAt), r.ProviderRef
}

func periodKey(inv *billing.Invoice) *string {
	if inv.SubscriptionID == "" {
		return nil
	}
	k := inv.SubscriptionID + "/" + utc(inv.PeriodStart).Format(time.RFC3339Nano)
	return &k
}

func (s *Store) CreateInvoice(ctx context.Context, inv *billing.Invoice) error {
	return s.InTx(ctx, func(ctx context.Context) error {
		pk := periodKey(inv)
		q := s.invoices.Query().Where(s.ic.Number.Eq(inv.Number))
		if pk != nil {
			q = s.invoices.Query().Where(s.ic.Number.Eq(inv.Number).Or(s.ic.PeriodKey.Eq(pk)))
		}
		n, err := s.invoices.Count(ctx, q)
		if err != nil {
			return err
		}
		if n > 0 {
			return billing.ErrConflict.With("the invoice number or period exists")
		}
		_, err = s.invoices.Insert(ctx, &invoiceRow{inv.ID, inv.Number, inv.CustomerID, pk, inv.Status, utcPtr(inv.NextAttemptAt),
			inv.ProviderRef, utc(inv.CreatedAt), encode(inv)})
		return err
	})
}

func (s *Store) UpdateInvoice(ctx context.Context, inv *billing.Invoice, fromStatus string) error {
	n, err := s.invoices.UpdateWhere(ctx, s.invoices.Query().Where(s.ic.ID.Eq(inv.ID)).Where(s.ic.Status.Eq(fromStatus)),
		s.ic.Status.Set(inv.Status), s.ic.NextAttemptAt.Set(utcPtr(inv.NextAttemptAt)), s.ic.ProviderRef.Set(inv.ProviderRef),
		s.ic.Data.Set(encode(inv)))
	if err != nil {
		return err
	}
	if n == 0 {
		cur, err := s.Invoice(ctx, inv.ID)
		if err != nil {
			return err
		}
		return billing.ErrState.With("the invoice is " + cur.Status)
	}
	return nil
}

func (s *Store) invoice(ctx context.Context, p field.Pred) (*billing.Invoice, error) {
	r, err := s.invoices.FindOne(ctx, s.invoices.Query().Where(p))
	if err != nil {
		return nil, notFound(err)
	}
	inv, err := decode[billing.Invoice](r.Data)
	if err == nil {
		fixInvoice(r, inv)
	}
	return inv, err
}

func (s *Store) Invoice(ctx context.Context, id string) (*billing.Invoice, error) {
	return s.invoice(ctx, s.ic.ID.Eq(id))
}

func (s *Store) InvoiceByRef(ctx context.Context, ref string) (*billing.Invoice, error) {
	if ref == "" {
		return nil, billing.ErrNotFound
	}
	return s.invoice(ctx, s.ic.ProviderRef.Eq(ref))
}

func (s *Store) Invoices(ctx context.Context, customerID, status, before string, limit int) ([]*billing.Invoice, error) {
	q := s.invoices.Query()
	if customerID != "" {
		q = q.Where(s.ic.CustomerID.Eq(customerID))
	}
	if status != "" {
		q = q.Where(s.ic.Status.Eq(status))
	}
	if before != "" {
		cur, err := s.invoices.FindOne(ctx, s.invoices.Query().Where(s.ic.ID.Eq(before)))
		if err != nil {
			return []*billing.Invoice{}, nil
		}
		at := utc(cur.CreatedAt)
		q = q.Where(s.ic.CreatedAt.Lt(at).Or(s.ic.CreatedAt.Eq(at).And(s.ic.ID.Lt(before))))
	}
	rows, err := s.invoices.Find(ctx, q.OrderBy(s.ic.CreatedAt.OrderDesc(), s.ic.ID.OrderDesc()).Take(limit))
	if err != nil {
		return nil, err
	}
	return decodeAll[invoiceRow, billing.Invoice](rows, func(r *invoiceRow) string { return r.Data }, fixInvoice)
}

func (s *Store) ClaimInvoice(ctx context.Context, id string, now, until time.Time) (bool, error) {
	n, u := utc(now), utc(until)
	c, err := s.invoices.UpdateWhere(ctx, s.invoices.Query().Where(s.ic.ID.Eq(id)).Where(s.ic.Status.Eq(billing.InvoiceOpen)).
		Where(s.ic.NextAttemptAt.Lte(&n)), s.ic.NextAttemptAt.Set(&u))
	return c == 1, err
}

func (s *Store) InvoicesToCharge(ctx context.Context, now time.Time, limit int) ([]*billing.Invoice, error) {
	n := utc(now)
	rows, err := s.invoices.Find(ctx, s.invoices.Query().Where(s.ic.Status.Eq(billing.InvoiceOpen)).Where(s.ic.NextAttemptAt.Lte(&n)).
		OrderBy(s.ic.NextAttemptAt.OrderAsc(), s.ic.ID.OrderAsc()).Take(limit))
	if err != nil {
		return nil, err
	}
	return decodeAll[invoiceRow, billing.Invoice](rows, func(r *invoiceRow) string { return r.Data }, fixInvoice)
}

// NextInvoiceSeq increments a counter row: the UPDATE locks it until the
// transaction ends, so numbers are gapless and never repeat.
func (s *Store) NextInvoiceSeq(ctx context.Context, prefix string, year int) (int, error) {
	k := prefix + "/" + strconv.Itoa(year)
	var n int64
	err := s.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.exec(ctx, "insert", `INSERT INTO {P}invoice_seqs (k, n) VALUES (?, 0) ON CONFLICT (k) DO NOTHING`, k); err != nil {
			return err
		}
		return s.db.Gateway().QueryRow(ctx, s.sql(`UPDATE {P}invoice_seqs SET n = n + 1 WHERE k = ? RETURNING n`), []any{k}).Scan(&n)
	})
	return int(n), err
}

// ── notices, provider events ──

func (s *Store) NoticeLimit(ctx context.Context, customerID string, periodStart time.Time) (bool, error) {
	n, err := s.exec(ctx, "insert", `INSERT INTO {P}notices (k) VALUES (?) ON CONFLICT (k) DO NOTHING`,
		customerID+"/"+utc(periodStart).Format(time.RFC3339Nano))
	return n == 1, err
}

func (s *Store) SeenProviderEvent(ctx context.Context, provider, eventID string, at time.Time) (bool, error) {
	n, err := s.exec(ctx, "insert", `INSERT INTO {P}provider_events (provider, event_id, at) VALUES (?, ?, ?)
		ON CONFLICT (provider, event_id) DO NOTHING`, provider, eventID, utc(at))
	return n == 1, err
}

// ── events ──

type eventRow struct {
	ID          string     `db:"id"`
	Type        string     `db:"type"`
	CustomerID  string     `db:"customer_id"`
	OwnerID     string     `db:"owner_id"`
	Data        string     `db:"data"`
	CreatedAt   time.Time  `db:"created_at"`
	Attempts    int        `db:"attempts"`
	NextAt      time.Time  `db:"next_at"`
	DeliveredAt *time.Time `db:"delivered_at"`
	LastError   string     `db:"last_error"`
}

type eventCols struct {
	ID, LastError     field.Field[string]
	Attempts          field.Field[int]
	CreatedAt, NextAt field.Field[time.Time]
	DeliveredAt       field.Field[*time.Time]
}

func newEventCols(t string) eventCols {
	return eventCols{str(t, "id"), str(t, "last_error"), field.Col[int](t, "attempts"), ts(t, "created_at"), ts(t, "next_at"), tsp(t, "delivered_at")}
}

func (r *eventRow) event() *billing.Event {
	data := json.RawMessage(r.Data)
	return &billing.Event{ID: r.ID, Type: r.Type, CustomerID: r.CustomerID, OwnerID: r.OwnerID, Data: data, CreatedAt: utc(r.CreatedAt),
		Attempts: r.Attempts, NextAt: utc(r.NextAt), DeliveredAt: utcPtr(r.DeliveredAt), LastError: r.LastError}
}

func (s *Store) AddEvent(ctx context.Context, e *billing.Event) error {
	data := string(e.Data)
	if data == "" {
		data = "null"
	}
	_, err := s.events.Insert(ctx, &eventRow{e.ID, e.Type, e.CustomerID, e.OwnerID, data, utc(e.CreatedAt), e.Attempts, utc(e.NextAt),
		utcPtr(e.DeliveredAt), e.LastError})
	return err
}

func (s *Store) ClaimEvents(ctx context.Context, now, lease time.Time, limit int) ([]*billing.Event, error) {
	n, l := utc(now), utc(lease)
	rows, err := s.events.Find(ctx, s.events.Query().Where(s.ec.DeliveredAt.IsNull()).Where(s.ec.NextAt.Lte(n)).
		OrderBy(s.ec.CreatedAt.OrderAsc(), s.ec.ID.OrderAsc()).Take(limit))
	if err != nil {
		return nil, err
	}
	out := []*billing.Event{}
	for i := range rows {
		r := &rows[i]
		c, err := s.events.UpdateWhere(ctx, s.events.Query().Where(s.ec.ID.Eq(r.ID)).Where(s.ec.DeliveredAt.IsNull()).
			Where(s.ec.NextAt.Eq(r.NextAt)), s.ec.NextAt.Set(l))
		if err != nil {
			return out, err
		}
		if c == 1 {
			out = append(out, r.event())
		}
	}
	return out, nil
}

func (s *Store) FinishEvent(ctx context.Context, id string, deliveredAt time.Time, next *time.Time, lastErr string) error {
	q := s.events.Query().Where(s.ec.ID.Eq(id))
	var err error
	var n int64
	if next != nil {
		cur, ferr := s.events.FindOne(ctx, q)
		if ferr != nil {
			return notFound(ferr)
		}
		n, err = s.events.UpdateWhere(ctx, q, s.ec.Attempts.Set(cur.Attempts+1), s.ec.NextAt.Set(utc(*next)), s.ec.LastError.Set(lastErr))
	} else {
		d := utc(deliveredAt)
		n, err = s.events.UpdateWhere(ctx, q, s.ec.DeliveredAt.Set(&d), s.ec.LastError.Set(""))
	}
	if err == nil && n == 0 {
		return billing.ErrNotFound
	}
	return err
}

// ── locks ──

func (s *Store) Lock(ctx context.Context, name, owner string, now, until time.Time) (bool, error) {
	n, err := s.exec(ctx, "insert", `INSERT INTO {P}locks (name, owner, lease_until) VALUES (?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET owner = excluded.owner, lease_until = excluded.lease_until
		WHERE {P}locks.owner = excluded.owner OR {P}locks.lease_until <= ?`, name, owner, utc(until), utc(now))
	return n == 1, err
}

func (s *Store) Unlock(ctx context.Context, name, owner string) error {
	_, err := s.exec(ctx, "delete", `DELETE FROM {P}locks WHERE name = ? AND owner = ?`, name, owner)
	return err
}
