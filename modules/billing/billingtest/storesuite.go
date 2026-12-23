package billingtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
)

func id(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

// StoreSuite checks a billing.Store implementation; newStore returns an
// empty store per subtest.
func StoreSuite(t *testing.T, newStore func(t *testing.T) billing.Store) {
	ctx := context.Background()
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	// Rows are listed by creation time: each helper row gets a later one.
	var tick atomic.Int64
	later := func() time.Time { return t0.Add(time.Duration(tick.Add(1)) * time.Millisecond) }

	customer := func(t *testing.T, s billing.Store, owner string) *billing.Customer {
		t.Helper()
		c := &billing.Customer{ID: id("cus"), OwnerID: owner, Name: "Ana", Email: owner + "@example.com", Currency: "BRL",
			Status: billing.CustomerActive, CreatedAt: later()}
		if err := s.CreateCustomer(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	invoice := func(t *testing.T, s billing.Store, c *billing.Customer, number string, next *time.Time) *billing.Invoice {
		t.Helper()
		inv := &billing.Invoice{ID: id("inv"), Number: number, CustomerID: c.ID, Currency: "BRL", PeriodStart: t0, PeriodEnd: t0,
			Lines:    []billing.Line{{Description: "Pro", QuantityMilli: 1000, UnitMicros: 49_000_000, Amount: 4900}},
			Subtotal: 4900, Total: 4900, Status: billing.InvoiceOpen, DueAt: t0, NextAttemptAt: next, CreatedAt: later()}
		if err := s.CreateInvoice(ctx, inv); err != nil {
			t.Fatal(err)
		}
		return inv
	}

	t.Run("Customers", func(t *testing.T) {
		s := newStore(t)
		c := customer(t, s, "t1")
		if err := s.CreateCustomer(ctx, &billing.Customer{ID: id("cus"), OwnerID: "t1", Currency: "BRL", Status: "active", CreatedAt: t0}); !errors.Is(err, billing.ErrConflict) {
			t.Fatalf("second customer of an owner: %v", err)
		}
		c.Provider, c.ProviderID, c.SpendLimit = "stripe", "cus_x", 100
		if err := s.UpdateCustomer(ctx, c); err != nil {
			t.Fatal(err)
		}
		got, err := s.CustomerByOwner(ctx, "t1")
		if err != nil || got.ID != c.ID || got.SpendLimit != 100 || got.Email != "t1@example.com" || got.CreatedAt.IsZero() {
			t.Fatalf("by owner %+v %v", got, err)
		}
		if got, err := s.CustomerByProvider(ctx, "stripe", "cus_x"); err != nil || got.ID != c.ID {
			t.Fatalf("by provider %v", err)
		}
		if _, err := s.CustomerByProvider(ctx, "asaas", "cus_x"); !errors.Is(err, billing.ErrNotFound) {
			t.Fatalf("other provider: %v", err)
		}
		if _, err := s.Customer(ctx, id("cus")); !errors.Is(err, billing.ErrNotFound) {
			t.Fatalf("missing: %v", err)
		}
		c2 := customer(t, s, "t2")
		c3 := customer(t, s, "t3")
		c3.Status = billing.CustomerSuspended
		_ = s.UpdateCustomer(ctx, c3)
		page, _ := s.Customers(ctx, "", "", 2)
		if len(page) != 2 || page[0].ID != c.ID || page[1].ID != c2.ID {
			t.Fatalf("page 1 %v", page)
		}
		page, _ = s.Customers(ctx, "", c2.ID, 2)
		if len(page) != 1 || page[0].ID != c3.ID {
			t.Fatalf("page 2 %v", page)
		}
		if page, _ = s.Customers(ctx, billing.CustomerSuspended, "", 10); len(page) != 1 {
			t.Fatalf("by status %v", page)
		}
	})

	t.Run("Prices", func(t *testing.T) {
		s := newStore(t)
		p := &billing.Price{ID: id("prc"), Key: "plan:pro:month", Name: "Pro", Kind: "recurring", Currency: "BRL", Interval: billing.Month,
			UnitMicros: 49_000_000, Active: true, CreatedAt: t0}
		if err := s.CreatePrice(ctx, p); err != nil {
			t.Fatal(err)
		}
		if got, err := s.PriceByKey(ctx, "plan:pro:month", "BRL"); err != nil || got.ID != p.ID || got.UnitMicros != 49_000_000 {
			t.Fatalf("by key %+v %v", got, err)
		}
		if _, err := s.PriceByKey(ctx, "plan:pro:month", "USD"); !errors.Is(err, billing.ErrNotFound) {
			t.Fatal(err)
		}
		p.Active = false
		_ = s.UpdatePrice(ctx, p)
		if _, err := s.PriceByKey(ctx, "plan:pro:month", "BRL"); !errors.Is(err, billing.ErrNotFound) {
			t.Fatalf("archived price by key: %v", err)
		}
		if all, _ := s.Prices(ctx, false); len(all) != 1 {
			t.Fatal(all)
		}
		if act, _ := s.Prices(ctx, true); len(act) != 0 {
			t.Fatal(act)
		}
	})

	t.Run("Subscriptions", func(t *testing.T) {
		s := newStore(t)
		c := customer(t, s, "t1")
		trial := t0.AddDate(0, 0, 14)
		sub := &billing.Subscription{ID: id("sub"), CustomerID: c.ID, Plan: "pro", Interval: billing.Month,
			Items: []billing.Item{{PriceID: "p1", Quantity: 2}}, Status: billing.SubTrialing, Anchor: trial, PeriodStart: t0,
			PeriodEnd: trial, TrialEnd: &trial, CreatedAt: t0}
		if err := s.CreateSubscription(ctx, sub); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateSubscription(ctx, &billing.Subscription{ID: id("sub"), CustomerID: c.ID, Status: billing.SubActive, CreatedAt: t0}); !errors.Is(err, billing.ErrConflict) {
			t.Fatalf("two live subscriptions: %v", err)
		}
		got, err := s.CurrentSubscription(ctx, c.ID)
		if err != nil || got.ID != sub.ID || len(got.Items) != 1 || got.Items[0].Quantity != 2 || got.TrialEnd == nil || !got.TrialEnd.Equal(trial) {
			t.Fatalf("current %+v %v", got, err)
		}
		if l, _ := s.TrialsEnding(ctx, trial.Add(-time.Hour), 10); len(l) != 0 {
			t.Fatal("trial ending early")
		}
		if l, _ := s.TrialsEnding(ctx, trial, 10); len(l) != 1 {
			t.Fatal("trial ending")
		}
		if l, _ := s.DueSubscriptions(ctx, trial.Add(-time.Second), 10); len(l) != 0 {
			t.Fatal("due early")
		}
		if l, _ := s.DueSubscriptions(ctx, trial, 10); len(l) != 1 {
			t.Fatal("due")
		}
		sub.Status, sub.PendingPlan, sub.PendingInterval, sub.TrialNoticeSent = billing.SubCanceled, "basic", billing.Year, true
		if err := s.UpdateSubscription(ctx, sub); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Subscription(ctx, sub.ID); got.PendingPlan != "basic" || got.PendingInterval != billing.Year || !got.TrialNoticeSent {
			t.Fatalf("update %+v", got)
		}
		if _, err := s.CurrentSubscription(ctx, c.ID); !errors.Is(err, billing.ErrNotFound) {
			t.Fatal("canceled is current")
		}
		if l, _ := s.DueSubscriptions(ctx, trial, 10); len(l) != 0 {
			t.Fatal("canceled is due")
		}
		if l, _ := s.Subscriptions(ctx, c.ID); len(l) != 1 {
			t.Fatal(l)
		}
	})

	t.Run("UsageAndCharges", func(t *testing.T) {
		s := newStore(t)
		c := customer(t, s, "t1")
		c2 := customer(t, s, "t2")
		for i, u := range []struct {
			c     *billing.Customer
			meter string
			milli int64
			at    time.Time
			key   string
			ok    bool
		}{{c, "calls", 1500, t0, "a", true}, {c, "calls", 1500, t0, "a", false}, {c2, "calls", 7, t0, "a", true},
			{c, "calls", 500, t0.Add(time.Hour), "b", true}, {c, "gb", 3, t0, "c", true}, {c, "calls", 9, t0.AddDate(0, 1, 0), "d", true}} {
			ok, err := s.AddUsage(ctx, u.c.ID, u.meter, u.milli, u.at, u.key)
			if err != nil || ok != u.ok {
				t.Fatalf("usage %d: %v %v", i, ok, err)
			}
		}
		got, err := s.UsageBetween(ctx, c.ID, t0, t0.AddDate(0, 1, 0))
		if err != nil || got["calls"] != 2000 || got["gb"] != 3 || len(got) != 2 {
			t.Fatalf("usage %v %v", got, err)
		}
		ch := &billing.Charge{ID: id("chg"), CustomerID: c.ID, Description: "Setup", Amount: 500, CreatedAt: t0}
		_ = s.AddCharge(ctx, ch)
		_ = s.AddCharge(ctx, &billing.Charge{ID: id("chg"), CustomerID: c2.ID, Description: "x", Amount: 1, CreatedAt: t0})
		if l, _ := s.PendingCharges(ctx, c.ID); len(l) != 1 || l[0].Amount != 500 {
			t.Fatal(l)
		}
		if err := s.BillCharges(ctx, []string{ch.ID}, "inv_1"); err != nil {
			t.Fatal(err)
		}
		if l, _ := s.PendingCharges(ctx, c.ID); len(l) != 0 {
			t.Fatal("billed charge pending")
		}
		first, _ := s.NoticeLimit(ctx, c.ID, t0)
		again, _ := s.NoticeLimit(ctx, c.ID, t0)
		next, _ := s.NoticeLimit(ctx, c.ID, t0.AddDate(0, 1, 0))
		if !first || again || !next {
			t.Fatal("notice limit", first, again, next)
		}
	})

	t.Run("CouponsAndCredits", func(t *testing.T) {
		s := newStore(t)
		c := customer(t, s, "t1")
		cp := &billing.Coupon{ID: id("cpn"), Code: "HALF", PercentOff: 50, Duration: billing.CouponOnce, MaxRedemptions: 2, CreatedAt: t0}
		if err := s.CreateCoupon(ctx, cp); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateCoupon(ctx, &billing.Coupon{ID: id("cpn"), Code: "HALF", PercentOff: 1, Duration: billing.CouponOnce, CreatedAt: t0}); !errors.Is(err, billing.ErrConflict) {
			t.Fatalf("duplicate code: %v", err)
		}
		var ok atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if s.RedeemCoupon(ctx, cp.ID) == nil {
					ok.Add(1)
				}
			})
		}
		wg.Wait()
		if ok.Load() != 2 {
			t.Fatalf("redeemed %d of 2", ok.Load())
		}
		if got, _ := s.CouponByCode(ctx, "HALF"); got.Redemptions != 2 {
			t.Fatal(got)
		}
		exp := t0.AddDate(0, 1, 0)
		cr := &billing.Credit{ID: id("cre"), CustomerID: c.ID, Currency: "BRL", Amount: 300, Remaining: 300, Reason: "Sorry", ExpiresAt: &exp, CreatedAt: t0}
		_ = s.AddCredit(ctx, cr)
		cr.Remaining = 100
		_ = s.UpdateCredit(ctx, cr)
		if l, _ := s.Credits(ctx, c.ID); len(l) != 1 || l[0].Remaining != 100 || !l[0].ExpiresAt.Equal(exp) {
			t.Fatal(l)
		}
	})

	t.Run("Invoices", func(t *testing.T) {
		s := newStore(t)
		c := customer(t, s, "t1")
		due := t0
		inv := invoice(t, s, c, "INV-2026-000001", &due)
		if err := s.CreateInvoice(ctx, &billing.Invoice{ID: id("inv"), Number: "INV-2026-000001", CustomerID: c.ID, Currency: "BRL",
			Status: billing.InvoiceOpen, CreatedAt: t0}); !errors.Is(err, billing.ErrConflict) {
			t.Fatalf("duplicate number: %v", err)
		}
		got, err := s.Invoice(ctx, inv.ID)
		if err != nil || len(got.Lines) != 1 || got.Lines[0].UnitMicros != 49_000_000 || got.Total != 4900 || !got.NextAttemptAt.Equal(due) {
			t.Fatalf("invoice %+v %v", got, err)
		}
		if l, _ := s.InvoicesToCharge(ctx, t0.Add(-time.Second), 10); len(l) != 0 {
			t.Fatal("charged early")
		}
		if l, _ := s.InvoicesToCharge(ctx, t0, 10); len(l) != 1 {
			t.Fatal("not due")
		}
		var claimed atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if ok, err := s.ClaimInvoice(ctx, inv.ID, t0, t0.Add(10*time.Minute)); err == nil && ok {
					claimed.Add(1)
				}
			})
		}
		wg.Wait()
		if claimed.Load() != 1 {
			t.Fatalf("claimed %d times", claimed.Load())
		}
		if l, _ := s.InvoicesToCharge(ctx, t0.Add(time.Minute), 10); len(l) != 0 {
			t.Fatal("claimed invoice is due")
		}
		got.Status, got.ProviderRef = billing.InvoicePaid, "pay_1"
		if err := s.UpdateInvoice(ctx, got, billing.InvoiceOpen); err != nil {
			t.Fatal(err)
		}
		if err := s.UpdateInvoice(ctx, got, billing.InvoiceOpen); !errors.Is(err, billing.ErrState) {
			t.Fatalf("conditional update: %v", err)
		}
		if r, err := s.InvoiceByRef(ctx, "pay_1"); err != nil || r.ID != inv.ID {
			t.Fatal(err)
		}
		inv2 := invoice(t, s, c, "INV-2026-000002", nil)
		inv3 := invoice(t, s, c, "INV-2026-000003", nil)
		page, _ := s.Invoices(ctx, c.ID, "", "", 2)
		if len(page) != 2 || page[0].ID != inv3.ID || page[1].ID != inv2.ID {
			t.Fatalf("page %v", page)
		}
		if page, _ = s.Invoices(ctx, c.ID, "", inv2.ID, 2); len(page) != 1 || page[0].ID != inv.ID {
			t.Fatalf("page 2 %v", page)
		}
		if page, _ = s.Invoices(ctx, "", billing.InvoicePaid, "", 10); len(page) != 1 {
			t.Fatalf("by status %v", page)
		}
		seen := map[int]bool{}
		var mu sync.Mutex
		for range 20 {
			wg.Go(func() {
				n, err := s.NextInvoiceSeq(ctx, "INV", 2026)
				mu.Lock()
				defer mu.Unlock()
				if err != nil || seen[n] {
					t.Errorf("seq %d %v", n, err)
				}
				seen[n] = true
			})
		}
		wg.Wait()
		if n, _ := s.NextInvoiceSeq(ctx, "INV", 2027); n != 1 {
			t.Fatalf("new year starts at %d", n)
		}
		first, _ := s.SeenProviderEvent(ctx, "stripe", "evt_1", t0)
		again, _ := s.SeenProviderEvent(ctx, "stripe", "evt_1", t0)
		other, _ := s.SeenProviderEvent(ctx, "asaas", "evt_1", t0)
		if !first || again || !other {
			t.Fatal("provider events", first, again, other)
		}
	})

	t.Run("Transactions", func(t *testing.T) {
		s := newStore(t)
		c := customer(t, s, "t1")
		boom := errors.New("boom")
		err := s.InTx(ctx, func(ctx context.Context) error {
			if _, err := s.AddUsage(ctx, c.ID, "calls", 1, t0, "k"); err != nil {
				return err
			}
			if _, err := s.NextInvoiceSeq(ctx, "TX", 2026); err != nil {
				return err
			}
			if err := s.CreateInvoice(ctx, &billing.Invoice{ID: id("inv"), Number: "TX-1", CustomerID: c.ID, Currency: "BRL",
				Status: billing.InvoiceOpen, CreatedAt: t0}); err != nil {
				return err
			}
			c.Name = "Changed"
			if err := s.UpdateCustomer(ctx, c); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatal(err)
		}
		if u, _ := s.UsageBetween(ctx, c.ID, t0, t0.Add(time.Hour)); u["calls"] != 0 {
			t.Fatal("usage kept")
		}
		if l, _ := s.Invoices(ctx, c.ID, "", "", 10); len(l) != 0 {
			t.Fatal("invoice kept")
		}
		if got, _ := s.Customer(ctx, c.ID); got.Name != "Ana" {
			t.Fatal("update kept")
		}
		if ok, _ := s.AddUsage(ctx, c.ID, "calls", 1, t0, "k"); !ok {
			t.Fatal("key kept")
		}
	})

	t.Run("LockOwner", func(t *testing.T) {
		s := newStore(t)
		customer(t, s, "t1")
		// Two transactions on one owner: the second waits for the first.
		var order []string
		var mu sync.Mutex
		mark := func(m string) { mu.Lock(); order = append(order, m); mu.Unlock() }
		inFirst := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			err := s.InTx(ctx, func(ctx context.Context) error {
				if err := s.LockOwner(ctx, "t1"); err != nil {
					return err
				}
				close(inFirst)
				time.Sleep(200 * time.Millisecond)
				mark("first done")
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
		<-inFirst
		err := s.InTx(ctx, func(ctx context.Context) error {
			if err := s.LockOwner(ctx, "t1"); err != nil {
				return err
			}
			mark("second locked")
			return nil
		})
		wg.Wait()
		if err != nil {
			t.Fatal(err)
		}
		if len(order) != 2 || order[0] != "first done" {
			t.Fatalf("order %v", order)
		}
		if err := s.InTx(ctx, func(ctx context.Context) error { return s.LockOwner(ctx, "nobody") }); err != nil {
			t.Fatalf("missing owner: %v", err)
		}
	})

	t.Run("EventsAndLocks", func(t *testing.T) {
		s := newStore(t)
		for i := range 3 {
			e := &billing.Event{ID: id("evt"), Type: billing.EventInvoicePaid, CustomerID: "c", OwnerID: "t1",
				Data: json.RawMessage(`{"n":1}`), CreatedAt: t0.Add(time.Duration(i) * time.Second), NextAt: t0}
			if err := s.AddEvent(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
		list, err := s.ClaimEvents(ctx, t0, t0.Add(time.Minute), 2)
		if err != nil || len(list) != 2 || string(list[0].Data) != `{"n":1}` || list[0].OwnerID != "t1" {
			t.Fatalf("claim %v %v", list, err)
		}
		if more, _ := s.ClaimEvents(ctx, t0, t0.Add(time.Minute), 10); len(more) != 1 {
			t.Fatalf("claimed twice: %d", len(more))
		}
		next := t0.Add(time.Hour)
		_ = s.FinishEvent(ctx, list[0].ID, t0, nil, "")
		_ = s.FinishEvent(ctx, list[1].ID, time.Time{}, &next, "down")
		l, _ := s.ClaimEvents(ctx, t0.Add(2*time.Minute), t0.Add(3*time.Minute), 10)
		if len(l) != 1 {
			t.Fatalf("after lease: %d", len(l))
		}
		_ = s.FinishEvent(ctx, l[0].ID, t0, nil, "")
		l, _ = s.ClaimEvents(ctx, next, next.Add(time.Minute), 10)
		if len(l) != 1 || l[0].ID != list[1].ID || l[0].Attempts != 1 || l[0].LastError != "down" {
			t.Fatalf("retry %+v", l)
		}

		if ok, _ := s.Lock(ctx, "round", "a", t0, t0.Add(time.Minute)); !ok {
			t.Fatal("lock")
		}
		if ok, _ := s.Lock(ctx, "round", "b", t0, t0.Add(time.Minute)); ok {
			t.Fatal("lock held twice")
		}
		if ok, _ := s.Lock(ctx, "round", "b", t0.Add(2*time.Minute), t0.Add(3*time.Minute)); !ok {
			t.Fatal("expired lock not taken")
		}
		_ = s.Unlock(ctx, "round", "a") // not the owner any more
		if ok, _ := s.Lock(ctx, "round", "a", t0.Add(2*time.Minute), t0.Add(3*time.Minute)); ok {
			t.Fatal("unlock by another owner")
		}
		_ = s.Unlock(ctx, "round", "b")
		if ok, _ := s.Lock(ctx, "round", "a", t0.Add(2*time.Minute), t0.Add(3*time.Minute)); !ok {
			t.Fatal("unlocked lock")
		}
	})
}
