package billing

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	nitrodomain "github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Billing is the module: build it with New.
type Billing struct {
	cfg       Config
	plansMu   sync.RWMutex
	plans     Plans
	store     Store
	providers map[string]Provider
	provider  Provider // default
	hooks     Hooks
	now       func() time.Time
	log       *slog.Logger
	owner     string // this process, for leases
	ownerOf   func(c *nitro.Ctx) (string, error)

	syncMu sync.Mutex
	synced bool

	wake chan struct{}

	couponMu    sync.Mutex // also guards collectAt
	couponFails map[string][]time.Time
	collectAt   map[string]time.Time

	cacheMu sync.Mutex
	cache   map[string]cachedStatus
}

// Option configures New.
type Option func(*Billing)

// WithPlans sets the catalog (required).
func WithPlans(p Plans) Option { return func(b *Billing) { b.plans = p } }

// WithStore sets the store (default: a MemoryStore).
func WithStore(s Store) Option { return func(b *Billing) { b.store = s } }

// WithProvider adds payment providers; the first is the default of new
// customers. Without one, invoices wait for MarkPaid.
func WithProvider(ps ...Provider) Option {
	return func(b *Billing) {
		for _, p := range ps {
			if b.provider == nil {
				b.provider = p
			}
			b.providers[p.Name()] = p
		}
	}
}

// WithHooks sets the hooks.
func WithHooks(h Hooks) Option { return func(b *Billing) { b.hooks = h } }

// WithClock replaces time.Now (tests).
func WithClock(now func() time.Time) Option { return func(b *Billing) { b.now = now } }

// WithLogger sets the logger (default slog.Default()).
func WithLogger(l *slog.Logger) Option { return func(b *Billing) { b.log = l } }

// New validates the configuration and the catalog.
func New(cfg Config, opts ...Option) (*Billing, error) {
	if err := cfg.defaults(); err != nil {
		return nil, err
	}
	b := &Billing{cfg: cfg, providers: map[string]Provider{}, now: time.Now, wake: make(chan struct{}, 1),
		couponFails: map[string][]time.Time{}, cache: map[string]cachedStatus{}}
	for _, o := range opts {
		o(b)
	}
	if b.plans.m == nil {
		return nil, errors.New("billing: no plans (WithPlans(billing.Define(...)))")
	}
	if err := b.plans.Err(); err != nil {
		return nil, err
	}
	if b.store == nil {
		b.store = NewMemoryStore()
	}
	if b.log == nil {
		b.log = slog.Default()
	}
	b.owner = newID("own")
	return b, nil
}

// Config is the validated configuration.
func (b *Billing) Config() Config { return b.cfg }

// Plans is the catalog.
func (b *Billing) Plans() Plans {
	b.plansMu.RLock()
	defer b.plansMu.RUnlock()
	return b.plans
}

// SetPlans replaces the catalog at run time, for apps whose plans live in
// their database. The new catalog is validated and its prices are synced
// before it takes effect; a changed price becomes a new version (the next
// invoice uses it). A plan left out keeps its prices: its subscriptions
// go on being billed, but nobody can subscribe or change to it.
func (b *Billing) SetPlans(ctx context.Context, p Plans) error {
	if p.m == nil {
		return errors.New("billing: no plans")
	}
	if err := p.Err(); err != nil {
		return err
	}
	b.syncMu.Lock()
	defer b.syncMu.Unlock()
	if err := b.store.InTx(ctx, func(ctx context.Context) error { return b.syncPlans(ctx, p) }); err != nil {
		return err
	}
	b.plansMu.Lock()
	b.plans = p
	b.plansMu.Unlock()
	b.synced = true
	b.cacheMu.Lock()
	b.cache = map[string]cachedStatus{}
	b.cacheMu.Unlock()
	return nil
}

// Store is the store.
func (b *Billing) Store() Store { return b.store }

// Provider returns a configured provider by name.
func (b *Billing) Provider(name string) (Provider, bool) {
	p, ok := b.providers[name]
	return p, ok
}

func (b *Billing) clock() time.Time { return b.now().UTC() }

func newID(prefix string) string {
	var r [12]byte
	_, _ = rand.Read(r[:])
	ts := uint64(time.Now().UnixMilli())
	var t [6]byte
	for i := 5; i >= 0; i-- {
		t[i] = byte(ts)
		ts >>= 8
	}
	return prefix + "_" + hex.EncodeToString(t[:]) + hex.EncodeToString(r[:])
}

// inTx runs fn in a transaction and wakes the event dispatcher after the
// commit.
func (b *Billing) inTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return b.store.InTx(ctx, func(ctx context.Context) error {
		if err := fn(ctx); err != nil {
			return err
		}
		nitrodomain.AfterCommit(ctx, func(context.Context) { b.notify() })
		return nil
	})
}

func (b *Billing) notify() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// emit appends an event to the outbox, inside the caller's transaction.
func (b *Billing) emit(ctx context.Context, typ string, c *Customer, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	now := b.clock()
	e := &Event{ID: newID("evt"), Type: typ, Data: raw, CreatedAt: now, NextAt: now}
	if c != nil {
		e.CustomerID, e.OwnerID = c.ID, c.OwnerID
		b.invalidate(c.OwnerID)
	}
	return b.store.AddEvent(ctx, e)
}

// sync creates the catalog's prices in the store, once per process: a
// plan whose amount changed gets a new price and the old one is archived
// (current subscriptions keep it until they change).
func (b *Billing) sync(ctx context.Context) error {
	b.syncMu.Lock()
	defer b.syncMu.Unlock()
	if b.synced {
		return nil
	}
	err := b.store.InTx(ctx, func(ctx context.Context) error { return b.syncPlans(ctx, b.Plans()) })
	if err == nil {
		b.synced = true
	}
	return err
}

// syncPlans makes every price of the catalog an active price version.
func (b *Billing) syncPlans(ctx context.Context, plans Plans) error {
	for _, p := range plans.All() {
		for iv, byCur := range p.Recurring {
			for cur, amount := range byCur {
				micros, err := domain.MicrosOf(amount, cur)
				if err != nil {
					return err
				}
				want := Price{Key: recurringKey(p.Name, iv), Name: p.Title, Kind: domain.Recurring, Currency: cur, Interval: iv, UnitMicros: micros}
				if err := b.ensurePrice(ctx, want); err != nil {
					return err
				}
			}
		}
		for _, m := range p.Meters {
			for cur, micros := range m.UnitMicros {
				want := Price{Key: meterKey(p.Name, m.Meter), Name: p.Title + " · " + m.Meter, Kind: domain.Metered, Currency: cur,
					UnitMicros: micros, Meter: m.Meter, Unit: m.Unit, IncludedMilli: m.IncludedUnits * 1000}
				if err := b.ensurePrice(ctx, want); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (b *Billing) ensurePrice(ctx context.Context, want Price) error {
	if err := domain.ValidatePrice(want); err != nil {
		return fmt.Errorf("billing: price %s: %w", want.Key, err)
	}
	old, err := b.store.PriceByKey(ctx, want.Key, want.Currency)
	switch {
	case err == nil:
		if old.UnitMicros == want.UnitMicros && old.IncludedMilli == want.IncludedMilli && old.Name == want.Name &&
			old.Unit == want.Unit && old.Interval == want.Interval {
			return nil
		}
		old.Active = false
		if err := b.store.UpdatePrice(ctx, old); err != nil {
			return err
		}
	case !errors.Is(err, ErrNotFound):
		return err
	}
	want.ID, want.Active, want.CreatedAt = newID("prc"), true, b.clock()
	return b.store.CreatePrice(ctx, &want)
}

func (b *Billing) priceMap(ctx context.Context) (map[string]Price, error) {
	list, err := b.store.Prices(ctx, false)
	if err != nil {
		return nil, err
	}
	m := make(map[string]Price, len(list))
	for _, p := range list {
		m[p.ID] = *p
	}
	return m, nil
}

// providerOf is the customer's provider (nil when none is configured).
func (b *Billing) providerOf(c *Customer) Provider {
	if p, ok := b.providers[c.Provider]; ok {
		return p
	}
	return b.provider
}
