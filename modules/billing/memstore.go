package billing

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	nitrodomain "github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// MemoryStore keeps everything in memory: development and tests. Data is
// lost on restart and replicas do not share it.
type MemoryStore struct {
	mu        sync.Mutex
	customers map[string]Customer
	prices    map[string]Price
	subs      map[string]Subscription
	usage     []usageRow
	usageKeys map[string]bool
	charges   map[string]Charge
	coupons   map[string]Coupon
	credits   map[string]Credit
	invoices  map[string]Invoice
	seqs      map[string]int
	notices   map[string]bool
	seen      map[string]bool
	events    map[string]Event
	locks     map[string]memLock
	order     int64
	created   map[string]int64 // insertion order of rows
	owners    sync.Map         // owner id → *sync.Mutex (LockOwner)
}

type usageRow struct {
	customerID, meter string
	milli             int64
	at                time.Time
}

type memLock struct {
	owner string
	until time.Time
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{customers: map[string]Customer{}, prices: map[string]Price{}, subs: map[string]Subscription{},
		usageKeys: map[string]bool{}, charges: map[string]Charge{}, coupons: map[string]Coupon{}, credits: map[string]Credit{},
		invoices: map[string]Invoice{}, seqs: map[string]int{}, notices: map[string]bool{}, seen: map[string]bool{},
		events: map[string]Event{}, locks: map[string]memLock{}, created: map[string]int64{}}
}

type memTxKey struct{}

type memTx struct {
	undo []func()
	held map[string]*sync.Mutex
}

// LockOwner takes the owner's mutex until the transaction ends.
func (m *MemoryStore) LockOwner(ctx context.Context, ownerID string) error {
	tx, _ := ctx.Value(memTxKey{}).(*memTx)
	if tx == nil || tx.held[ownerID] != nil {
		return nil
	}
	v, _ := m.owners.LoadOrStore(ownerID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	if tx.held == nil {
		tx.held = map[string]*sync.Mutex{}
	}
	tx.held[ownerID] = mu
	return nil
}

func (m *MemoryStore) record(ctx context.Context, fn func()) {
	if t, _ := ctx.Value(memTxKey{}).(*memTx); t != nil {
		t.undo = append(t.undo, fn)
	}
}

// InTx implements Store. Inside another Transactor's transaction (the
// app's database), the changes are undone if that one rolls back.
func (m *MemoryStore) InTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if t, _ := ctx.Value(memTxKey{}).(*memTx); t != nil {
		return fn(ctx)
	}
	outer := ctx
	ctx, scope, owner := nitrodomain.BeginTxScope(ctx)
	tx := &memTx{}
	ctx = context.WithValue(ctx, memTxKey{}, tx)
	defer func() {
		for _, mu := range tx.held {
			mu.Unlock()
		}
	}()
	defer func() {
		if p := recover(); p != nil {
			m.rollback(tx)
			if owner {
				scope.Rollback(outer)
			}
			panic(p)
		}
	}()
	if err = fn(ctx); err != nil {
		m.rollback(tx)
		if owner {
			scope.Rollback(outer)
		}
		return err
	}
	if owner {
		scope.Commit(outer)
	} else {
		nitrodomain.AfterRollback(ctx, func(context.Context) { m.rollback(tx) })
	}
	return nil
}

func (m *MemoryStore) rollback(tx *memTx) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(tx.undo) - 1; i >= 0; i-- {
		tx.undo[i]()
	}
	tx.undo = nil
}

// put sets key in table, recording how to undo it. Under m.mu.
func put[T any](m *MemoryStore, ctx context.Context, table map[string]T, key string, v T) {
	old, had := table[key]
	table[key] = v
	if _, ok := m.created[key]; !ok {
		m.order++
		m.created[key] = m.order
	}
	m.record(ctx, func() {
		if had {
			table[key] = old
		} else {
			delete(table, key)
		}
	})
}

func cloneSub(s Subscription) Subscription {
	s.Items = slices.Clone(s.Items)
	return s
}

func cloneInv(i Invoice) Invoice {
	i.Lines = slices.Clone(i.Lines)
	return i
}

// ── customers ──

func (m *MemoryStore) CreateCustomer(ctx context.Context, c *Customer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.customers {
		if x.OwnerID == c.OwnerID {
			return ErrConflict.With("the owner already has a customer")
		}
	}
	put(m, ctx, m.customers, c.ID, *c)
	return nil
}

func (m *MemoryStore) UpdateCustomer(ctx context.Context, c *Customer) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.customers[c.ID]; !ok {
		return ErrNotFound
	}
	put(m, ctx, m.customers, c.ID, *c)
	return nil
}

func (m *MemoryStore) Customer(_ context.Context, id string) (*Customer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.customers[id]
	if !ok {
		return nil, ErrNotFound
	}
	return &c, nil
}

func (m *MemoryStore) findCustomer(ok func(Customer) bool) (*Customer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.customers {
		if ok(c) {
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) CustomerByOwner(_ context.Context, ownerID string) (*Customer, error) {
	return m.findCustomer(func(c Customer) bool { return c.OwnerID == ownerID })
}

func (m *MemoryStore) CustomerByProvider(_ context.Context, provider, providerID string) (*Customer, error) {
	return m.findCustomer(func(c Customer) bool { return c.Provider == provider && c.ProviderID == providerID && providerID != "" })
}

func (m *MemoryStore) Customers(_ context.Context, status, after string, limit int) ([]*Customer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []Customer
	for _, c := range m.customers {
		if status == "" || c.Status == status {
			all = append(all, c)
		}
	}
	sort.Slice(all, func(i, j int) bool { return m.created[all[i].ID] < m.created[all[j].ID] })
	out := []*Customer{}
	started := after == ""
	for _, c := range all {
		if !started {
			started = c.ID == after
			continue
		}
		if len(out) == limit {
			break
		}
		out = append(out, &c)
	}
	return out, nil
}

// ── prices ──

func (m *MemoryStore) CreatePrice(ctx context.Context, p *Price) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	put(m, ctx, m.prices, p.ID, *p)
	return nil
}

func (m *MemoryStore) UpdatePrice(ctx context.Context, p *Price) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.prices[p.ID]; !ok {
		return ErrNotFound
	}
	put(m, ctx, m.prices, p.ID, *p)
	return nil
}

func (m *MemoryStore) Price(_ context.Context, id string) (*Price, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.prices[id]
	if !ok {
		return nil, ErrNotFound
	}
	return &p, nil
}

func (m *MemoryStore) PriceByKey(_ context.Context, key string, cur Currency) (*Price, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.prices {
		if p.Key == key && p.Currency == cur && p.Active {
			return &p, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) Prices(_ context.Context, activeOnly bool) ([]*Price, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []*Price{}
	for _, p := range m.prices {
		if !activeOnly || p.Active {
			out = append(out, &p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return m.created[out[i].ID] < m.created[out[j].ID] })
	return out, nil
}

// ── subscriptions ──

func (m *MemoryStore) CreateSubscription(ctx context.Context, s *Subscription) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.subs {
		if x.CustomerID == s.CustomerID && x.Status != SubCanceled {
			return ErrConflict.With("the customer already has a subscription")
		}
	}
	put(m, ctx, m.subs, s.ID, cloneSub(*s))
	return nil
}

func (m *MemoryStore) UpdateSubscription(ctx context.Context, s *Subscription) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.subs[s.ID]; !ok {
		return ErrNotFound
	}
	put(m, ctx, m.subs, s.ID, cloneSub(*s))
	return nil
}

func (m *MemoryStore) Subscription(_ context.Context, id string) (*Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.subs[id]
	if !ok {
		return nil, ErrNotFound
	}
	s = cloneSub(s)
	return &s, nil
}

func (m *MemoryStore) subsWhere(ok func(Subscription) bool, newest bool, limit int) []*Subscription {
	var list []Subscription
	for _, s := range m.subs {
		if ok(s) {
			list = append(list, cloneSub(s))
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if newest {
			return m.created[list[i].ID] > m.created[list[j].ID]
		}
		return m.created[list[i].ID] < m.created[list[j].ID]
	})
	out := []*Subscription{}
	for i := range list {
		if limit > 0 && len(out) == limit {
			break
		}
		out = append(out, &list[i])
	}
	return out
}

func (m *MemoryStore) Subscriptions(_ context.Context, customerID string) ([]*Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.subsWhere(func(s Subscription) bool { return s.CustomerID == customerID }, true, 0), nil
}

func (m *MemoryStore) CurrentSubscription(_ context.Context, customerID string) (*Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.subsWhere(func(s Subscription) bool { return s.CustomerID == customerID && s.Status != SubCanceled }, true, 1)
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return list[0], nil
}

func (m *MemoryStore) DueSubscriptions(_ context.Context, now time.Time, limit int) ([]*Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.subsWhere(func(s Subscription) bool { return s.Status != SubCanceled && !s.PeriodEnd.After(now) }, false, limit), nil
}

func (m *MemoryStore) TrialsEnding(_ context.Context, before time.Time, limit int) ([]*Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.subsWhere(func(s Subscription) bool {
		return s.Status == SubTrialing && !s.TrialNoticeSent && s.TrialEnd != nil && !s.TrialEnd.After(before)
	}, false, limit), nil
}

// ── usage ──

func (m *MemoryStore) AddUsage(ctx context.Context, customerID, meter string, milli int64, at time.Time, key string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := customerID + "\x00" + key
	if m.usageKeys[k] {
		return false, nil
	}
	m.usageKeys[k] = true
	m.usage = append(m.usage, usageRow{customerID, meter, milli, at})
	n := len(m.usage)
	m.record(ctx, func() {
		delete(m.usageKeys, k)
		m.usage = m.usage[:n-1]
	})
	return true, nil
}

func (m *MemoryStore) UsageBetween(_ context.Context, customerID string, from, to time.Time) (Usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := Usage{}
	for _, r := range m.usage {
		if r.customerID == customerID && !r.at.Before(from) && r.at.Before(to) {
			u[r.meter] += r.milli
		}
	}
	return u, nil
}

// ── charges ──

func (m *MemoryStore) AddCharge(ctx context.Context, c *Charge) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	put(m, ctx, m.charges, c.ID, *c)
	return nil
}

func (m *MemoryStore) PendingCharges(_ context.Context, customerID string) ([]*Charge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []*Charge{}
	for _, c := range m.charges {
		if c.CustomerID == customerID && c.InvoiceID == "" {
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return m.created[out[i].ID] < m.created[out[j].ID] })
	return out, nil
}

func (m *MemoryStore) BillCharges(ctx context.Context, ids []string, invoiceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		c, ok := m.charges[id]
		if !ok {
			return ErrNotFound
		}
		c.InvoiceID = invoiceID
		put(m, ctx, m.charges, id, c)
	}
	return nil
}

// ── coupons ──

func (m *MemoryStore) CreateCoupon(ctx context.Context, c *Coupon) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.coupons {
		if x.Code == c.Code {
			return ErrConflict.With("the code " + c.Code + " exists")
		}
	}
	put(m, ctx, m.coupons, c.ID, *c)
	return nil
}

func (m *MemoryStore) UpdateCoupon(ctx context.Context, c *Coupon) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.coupons[c.ID]; !ok {
		return ErrNotFound
	}
	put(m, ctx, m.coupons, c.ID, *c)
	return nil
}

func (m *MemoryStore) Coupon(_ context.Context, id string) (*Coupon, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.coupons[id]
	if !ok {
		return nil, ErrNotFound
	}
	return &c, nil
}

func (m *MemoryStore) CouponByCode(_ context.Context, code string) (*Coupon, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.coupons {
		if c.Code == code {
			return &c, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) Coupons(_ context.Context) ([]*Coupon, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []*Coupon{}
	for _, c := range m.coupons {
		out = append(out, &c)
	}
	sort.Slice(out, func(i, j int) bool { return m.created[out[i].ID] < m.created[out[j].ID] })
	return out, nil
}

func (m *MemoryStore) RedeemCoupon(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.coupons[id]
	if !ok {
		return ErrNotFound
	}
	if c.MaxRedemptions > 0 && c.Redemptions >= c.MaxRedemptions {
		return ErrState.With("the coupon was used up")
	}
	c.Redemptions++
	put(m, ctx, m.coupons, id, c)
	return nil
}

// ── credits ──

func (m *MemoryStore) AddCredit(ctx context.Context, c *Credit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	put(m, ctx, m.credits, c.ID, *c)
	return nil
}

func (m *MemoryStore) UpdateCredit(ctx context.Context, c *Credit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.credits[c.ID]; !ok {
		return ErrNotFound
	}
	put(m, ctx, m.credits, c.ID, *c)
	return nil
}

func (m *MemoryStore) Credits(_ context.Context, customerID string) ([]*Credit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []*Credit{}
	for _, c := range m.credits {
		if c.CustomerID == customerID {
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return m.created[out[i].ID] < m.created[out[j].ID] })
	return out, nil
}

// ── invoices ──

func (m *MemoryStore) CreateInvoice(ctx context.Context, inv *Invoice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.invoices {
		if x.Number == inv.Number {
			return ErrConflict.With("invoice number " + inv.Number + " exists")
		}
		if inv.SubscriptionID != "" && x.SubscriptionID == inv.SubscriptionID && x.PeriodStart.Equal(inv.PeriodStart) {
			return ErrConflict.With("the period was already invoiced")
		}
	}
	put(m, ctx, m.invoices, inv.ID, cloneInv(*inv))
	return nil
}

func (m *MemoryStore) UpdateInvoice(ctx context.Context, inv *Invoice, fromStatus string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.invoices[inv.ID]
	if !ok {
		return ErrNotFound
	}
	if cur.Status != fromStatus {
		return ErrState.With("the invoice is " + cur.Status)
	}
	put(m, ctx, m.invoices, inv.ID, cloneInv(*inv))
	return nil
}

func (m *MemoryStore) Invoice(_ context.Context, id string) (*Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invoices[id]
	if !ok {
		return nil, ErrNotFound
	}
	inv = cloneInv(inv)
	return &inv, nil
}

func (m *MemoryStore) InvoiceByRef(_ context.Context, ref string) (*Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, inv := range m.invoices {
		if ref != "" && inv.ProviderRef == ref {
			inv = cloneInv(inv)
			return &inv, nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) Invoices(_ context.Context, customerID, status, before string, limit int) ([]*Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var list []Invoice
	for _, inv := range m.invoices {
		if (customerID == "" || inv.CustomerID == customerID) && (status == "" || inv.Status == status) {
			list = append(list, cloneInv(inv))
		}
	}
	sort.Slice(list, func(i, j int) bool { return m.created[list[i].ID] > m.created[list[j].ID] })
	out := []*Invoice{}
	started := before == ""
	for i := range list {
		if !started {
			started = list[i].ID == before
			continue
		}
		if len(out) == limit {
			break
		}
		out = append(out, &list[i])
	}
	return out, nil
}

func (m *MemoryStore) ClaimInvoice(ctx context.Context, id string, now, until time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invoices[id]
	if !ok || inv.Status != InvoiceOpen || inv.NextAttemptAt == nil || inv.NextAttemptAt.After(now) {
		return false, nil
	}
	inv = cloneInv(inv)
	inv.NextAttemptAt = &until
	put(m, ctx, m.invoices, id, inv)
	return true, nil
}

func (m *MemoryStore) InvoicesToCharge(_ context.Context, now time.Time, limit int) ([]*Invoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var list []Invoice
	for _, inv := range m.invoices {
		if inv.Status == InvoiceOpen && inv.NextAttemptAt != nil && !inv.NextAttemptAt.After(now) {
			list = append(list, cloneInv(inv))
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].NextAttemptAt.Before(*list[j].NextAttemptAt) })
	out := []*Invoice{}
	for i := range list {
		if len(out) == limit {
			break
		}
		out = append(out, &list[i])
	}
	return out, nil
}

func (m *MemoryStore) NextInvoiceSeq(ctx context.Context, prefix string, year int) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := prefix + "\x00" + time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC).Format("2006")
	old, had := m.seqs[k]
	m.seqs[k] = old + 1
	m.record(ctx, func() {
		if m.seqs[k] != old+1 {
			return // a later invoice took the next number: leave a gap
		}
		if had {
			m.seqs[k] = old
		} else {
			delete(m.seqs, k)
		}
	})
	return old + 1, nil
}

// ── notices, provider events ──

func (m *MemoryStore) flag(ctx context.Context, set map[string]bool, k string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if set[k] {
		return false
	}
	set[k] = true
	m.record(ctx, func() { delete(set, k) })
	return true
}

func (m *MemoryStore) NoticeLimit(ctx context.Context, customerID string, periodStart time.Time) (bool, error) {
	return m.flag(ctx, m.notices, customerID+"\x00"+periodStart.UTC().Format(time.RFC3339Nano)), nil
}

func (m *MemoryStore) SeenProviderEvent(ctx context.Context, provider, eventID string, _ time.Time) (bool, error) {
	return m.flag(ctx, m.seen, provider+"\x00"+eventID), nil
}

// ── events ──

func (m *MemoryStore) AddEvent(ctx context.Context, e *Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	put(m, ctx, m.events, e.ID, *e)
	return nil
}

func (m *MemoryStore) ClaimEvents(_ context.Context, now, lease time.Time, limit int) ([]*Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var list []Event
	for _, e := range m.events {
		if e.DeliveredAt == nil && !e.NextAt.After(now) {
			list = append(list, e)
		}
	}
	sort.Slice(list, func(i, j int) bool { return m.created[list[i].ID] < m.created[list[j].ID] })
	out := []*Event{}
	for i := range list {
		if len(out) == limit {
			break
		}
		e := list[i]
		stored := m.events[e.ID]
		stored.NextAt = lease
		m.events[e.ID] = stored
		out = append(out, &e)
	}
	return out, nil
}

func (m *MemoryStore) FinishEvent(_ context.Context, id string, deliveredAt time.Time, next *time.Time, lastErr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.events[id]
	if !ok {
		return ErrNotFound
	}
	if next != nil {
		e.Attempts++
		e.NextAt, e.LastError = *next, lastErr
	} else {
		e.DeliveredAt, e.LastError = &deliveredAt, ""
	}
	m.events[id] = e
	return nil
}

// Events lists every stored event in order (tests).
func (m *MemoryStore) Events() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	var list []Event
	for _, e := range m.events {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool { return m.created[list[i].ID] < m.created[list[j].ID] })
	return list
}

// ── locks ──

func (m *MemoryStore) Lock(_ context.Context, name, owner string, now, until time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.locks[name]
	if ok && l.owner != owner && l.until.After(now) {
		return false, nil
	}
	m.locks[name] = memLock{owner, until}
	return true, nil
}

func (m *MemoryStore) Unlock(_ context.Context, name, owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.locks[name]; ok && l.owner == owner {
		delete(m.locks, name)
	}
	return nil
}
