package sqlstore_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/billingtest"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/manual"
)

// Races on the SQL store (T-21), 16 concurrent callers over two
// Billing instances (replicas). Run with -race -count=50 on Postgres.
const racers = 16

func eachSQL(t *testing.T, fn func(t *testing.T, store billing.Store)) {
	t.Run("memory", func(t *testing.T) { fn(t, billing.NewMemoryStore()) })
	t.Run("sqlite", func(t *testing.T) {
		db := openSQLite(t)
		if err := sqlstore.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
		fn(t, sqlstore.New(db))
	})
	t.Run("postgresql", func(t *testing.T) {
		db, prefix := openPostgres(t)
		if err := sqlstore.Migrate(ctx, db, sqlstore.WithPrefix(prefix)); err != nil {
			t.Fatal(err)
		}
		fn(t, sqlstore.New(db, sqlstore.WithPrefix(prefix)))
	})
}

func race(fn func(i int) error) int {
	var wins atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range racers {
		wg.Go(func() {
			<-start
			if fn(i) == nil {
				wins.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	return int(wins.Load())
}

type replicas struct {
	b     [2]*billing.Billing
	clock *billingtest.Clock
	pay   *manual.Provider
	paid  atomic.Int64 // invoice.paid events delivered
}

func newReplicas(t *testing.T, store billing.Store) *replicas {
	t.Helper()
	r := &replicas{clock: billingtest.NewClock()}
	r.pay = &manual.Provider{Secret: strings.Repeat("s", 32), Now: r.clock.Now}
	plans := billing.Define(billing.Plan("pro", billing.Monthly("BRL", 49_00)))
	seen := sync.Map{}
	for i := range r.b {
		b, err := billing.New(billing.Config{}, billing.WithPlans(plans), billing.WithStore(store), billing.WithProvider(r.pay),
			billing.WithClock(r.clock.Now), billing.WithHooks(billing.Hooks{OnEvent: func(_ context.Context, e billing.Event) error {
				if _, dup := seen.LoadOrStore(e.ID, true); !dup && e.Type == billing.EventInvoicePaid {
					r.paid.Add(1)
				}
				return nil
			}}))
		if err != nil {
			t.Fatal(err)
		}
		r.b[i] = b
	}
	return r
}

func (r *replicas) subscribe(t *testing.T, owner string) {
	t.Helper()
	if _, err := r.b[0].EnsureCustomer(ctx, owner, billing.CustomerInput{Name: "Team"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.b[0].Subscribe(ctx, owner, "pro", billing.Month); err != nil {
		t.Fatal(err)
	}
}

func TestRaceCoupons(t *testing.T) {
	eachSQL(t, func(t *testing.T, store billing.Store) {
		r := newReplicas(t, store)
		if _, err := r.b[0].CreateCoupon(ctx, billing.Coupon{Code: "HALF", PercentOff: 50, Duration: billing.CouponOnce}, "admin"); err != nil {
			t.Fatal(err)
		}
		if _, err := r.b[0].CreateCoupon(ctx, billing.Coupon{Code: "FEW", PercentOff: 10, Duration: billing.CouponOnce, MaxRedemptions: 3}, "admin"); err != nil {
			t.Fatal(err)
		}
		r.subscribe(t, "t0")
		// One owner, one coupon, 16 tries at once: applied once, counted once.
		if n := race(func(i int) error { _, err := r.b[i%2].ApplyCoupon(ctx, "t0", "HALF"); return err }); n != 1 {
			t.Fatalf("HALF applied %d times to one owner", n)
		}
		// 16 owners, 3 redemptions.
		for i := range racers {
			r.subscribe(t, fmt.Sprint("o", i))
		}
		if n := race(func(i int) error { _, err := r.b[i%2].ApplyCoupon(ctx, fmt.Sprint("o", i), "FEW"); return err }); n != 3 {
			t.Fatalf("FEW (max 3) redeemed %d times", n)
		}
		list, _ := r.b[0].Coupons(ctx)
		for _, c := range list {
			if want := map[string]int{"HALF": 1, "FEW": 3}[c.Code]; c.Redemptions != want {
				t.Fatalf("%s counts %d redemptions, want %d", c.Code, c.Redemptions, want)
			}
		}
	})
}

func TestRacePaymentNotifications(t *testing.T) {
	eachSQL(t, func(t *testing.T, store billing.Store) {
		r := newReplicas(t, store)
		r.subscribe(t, "t0")
		if _, err := r.b[0].AddCharge(ctx, "t0", billing.ChargeInput{Description: "Setup", Amount: 10_00}); err != nil {
			t.Fatal(err)
		}
		inv, err := r.b[0].InvoiceNow(ctx, "t0")
		if err != nil || inv.Status != billing.InvoiceOpen {
			t.Fatalf("invoice %+v %v", inv, err)
		}
		notice := func(id string) billing.WebhookRequest {
			body := fmt.Appendf(nil, `{"id":%q,"invoice_id":%q,"paid":true,"amount":%d,"currency":"BRL"}`, id, inv.ID, inv.Total)
			h := http.Header{}
			h.Set(manual.Header, r.pay.Sign(body))
			return billing.WebhookRequest{Header: h, Body: body}
		}
		// The same notification, and distinct ones for the same invoice, at once.
		race(func(i int) error {
			id := "n1"
			if i%2 == 1 {
				id = fmt.Sprint("n", i)
			}
			return r.b[i%2].HandleWebhook(ctx, "manual", notice(id))
		})
		for _, b := range r.b {
			if _, err := b.DeliverEvents(ctx); err != nil {
				t.Fatal(err)
			}
		}
		got, err := r.b[0].Invoice(ctx, "t0", inv.ID)
		if err != nil || got.Status != billing.InvoicePaid {
			t.Fatalf("invoice %+v %v", got, err)
		}
		if r.paid.Load() != 1 {
			t.Fatalf("invoice.paid published %d times", r.paid.Load())
		}
	})
}

func TestRaceRounds(t *testing.T) {
	eachSQL(t, func(t *testing.T, store billing.Store) {
		r := newReplicas(t, store)
		for i := range 10 {
			r.subscribe(t, fmt.Sprint("o", i))
		}
		r.clock.Advance(31 * 24 * time.Hour)
		race(func(i int) error { _, err := r.b[i%2].RunRound(ctx); return err })
		numbers := map[string]bool{}
		for i := range 10 {
			invs, err := r.b[0].Invoices(ctx, fmt.Sprint("o", i), "", "", 10)
			if err != nil || len(invs) != 1 || numbers[invs[0].Number] {
				t.Fatalf("o%d: %d invoices %v", i, len(invs), err)
			}
			numbers[invs[0].Number] = true
		}
	})
}
