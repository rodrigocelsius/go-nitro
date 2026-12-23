package billing_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/billingtest"
)

var ctx = context.Background()

const day = 24 * time.Hour

func catalog() billing.Plans {
	return billing.Define(
		billing.Plan("free", billing.Default(), billing.Limits{"projects": 1}),
		billing.Plan("basic", billing.Monthly("BRL", 20_00), billing.Yearly("BRL", 200_00), billing.Features("export"),
			billing.Limits{"projects": 3}),
		billing.Plan("pro", billing.Monthly("BRL", 49_00), billing.Yearly("BRL", 490_00), billing.Trial(14),
			billing.Features("export", "sso"), billing.Limits{"projects": -1},
			billing.Metered("api_calls", "call", billing.PerUnit("BRL", 1_000), billing.Included(1_000))),
	)
}

type kit struct {
	b      *billing.Billing
	store  *billing.MemoryStore
	clock  *billingtest.Clock
	pay    *billingtest.Provider
	events *billingtest.Events
}

func newKit(t *testing.T, opts ...billing.Option) *kit {
	t.Helper()
	k := &kit{store: billing.NewMemoryStore(), clock: billingtest.NewClock(), pay: billingtest.NewProvider(), events: &billingtest.Events{}}
	base := []billing.Option{billing.WithPlans(catalog()), billing.WithStore(k.store), billing.WithProvider(k.pay),
		billing.WithClock(k.clock.Now), billing.WithHooks(billing.Hooks{OnEvent: k.events.Hook})}
	b, err := billing.New(billing.Config{}, append(base, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	k.b = b
	return k
}

func (k *kit) round(t *testing.T) billing.RoundResult {
	t.Helper()
	res, err := k.b.RunRound(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.b.DeliverEvents(ctx); err != nil {
		t.Fatal(err)
	}
	return res
}

func (k *kit) customer(t *testing.T, owner string) *billing.Customer {
	t.Helper()
	c, err := k.b.EnsureCustomer(ctx, owner, billing.CustomerInput{Name: "Ana", Email: owner + "@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (k *kit) invoices(t *testing.T, owner string) []*billing.Invoice {
	t.Helper()
	list, err := k.b.Invoices(ctx, owner, "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestCatalogErrors(t *testing.T) {
	cases := []billing.Plans{
		billing.Define(billing.Plan("Bad Name")),
		billing.Define(billing.Plan("a"), billing.Plan("a")),
		billing.Define(billing.Plan("a", billing.Default()), billing.Plan("b", billing.Default())),
		billing.Define(billing.Plan("a", billing.Default(), billing.Monthly("BRL", 1))),
		billing.Define(billing.Plan("a", billing.Trial(7))),
		billing.Define(billing.Plan("a", billing.Monthly("BR", 1))),
		billing.Define(billing.Plan("a", billing.Monthly("BRL", -1))),
		billing.Define(billing.Plan("a", billing.Metered("calls", "call"))),
		billing.Define(billing.Plan("a", billing.Monthly("BRL", 1), billing.Metered("calls", "call", billing.PerUnit("USD", 1)))),
		billing.Define(billing.Plan("a", billing.Limits{"projects": -2})),
		billing.Define(billing.Plan("a", billing.Features("Bad Feature"))),
	}
	for i, c := range cases {
		if c.Err() == nil {
			t.Errorf("case %d: no error", i)
		}
		if _, err := billing.New(billing.Config{}, billing.WithPlans(c)); err == nil {
			t.Errorf("case %d: New accepted it", i)
		}
	}
	if _, err := billing.New(billing.Config{}); err == nil {
		t.Fatal("New without plans")
	}
	p, ok := catalog().Get("pro")
	if !ok || p.Title != "Pro" || !p.Has("sso") || p.Has("x") || p.TrialDays != 14 {
		t.Fatalf("pro %+v", p)
	}
	if n, ok := p.Limit("projects"); !ok || n != -1 {
		t.Fatal("limit")
	}
}

func TestMonthlyWithUsage(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	// A second subscription to pro has no trial: use basic first.
	ch, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Recurring != 20_00 || ch.Subscription.Status != billing.SubActive {
		t.Fatalf("change %+v", ch)
	}
	if _, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month); !errors.Is(err, billing.ErrConflict) {
		t.Fatalf("second subscribe: %v", err)
	}
	k.clock.Advance(31 * day)
	res := k.round(t)
	if res.Invoiced != 1 || res.Paid != 1 {
		t.Fatalf("round %+v", res)
	}
	invs := k.invoices(t, "t1")
	if len(invs) != 1 || invs[0].Total != 20_00 || invs[0].Status != billing.InvoicePaid || invs[0].Number != "INV-2026-000001" {
		t.Fatalf("invoices %+v", invs[0])
	}
	// A round again does nothing.
	if res := k.round(t); res.Invoiced != 0 || res.Charged != 0 {
		t.Fatalf("second round %+v", res)
	}
	got := strings.Join(k.events.Types(), ",")
	if got != "subscription.created,invoice.finalized,invoice.paid" {
		t.Fatalf("events %s", got)
	}
}

func TestMeteredAndTrial(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	ch, err := k.b.Subscribe(ctx, "t1", "pro", billing.Month)
	if err != nil {
		t.Fatal(err)
	}
	sub := ch.Subscription
	if sub.Status != billing.SubTrialing || sub.TrialEnd == nil || !sub.PeriodEnd.Equal(k.clock.Now().Add(14*day)) {
		t.Fatalf("trial %+v", sub)
	}
	// Usage in the trial is billed with the trial's (free) period.
	if ok, err := k.b.RecordUsage(ctx, "t1", "api_calls", 5_000_000, "u1"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, _ := k.b.RecordUsage(ctx, "t1", "api_calls", 5_000_000, "u1"); ok {
		t.Fatal("repeated key counted")
	}
	k.clock.Advance(11*day + time.Hour)
	if res := k.round(t); res.TrialNotices != 1 {
		t.Fatalf("notice %+v", res)
	}
	if res := k.round(t); res.TrialNotices != 0 {
		t.Fatal("notice twice")
	}
	k.clock.Advance(3 * day)
	if res := k.round(t); res.Invoiced != 1 {
		t.Fatalf("trial end %+v", res)
	}
	sub, _ = k.b.Subscription(ctx, "t1")
	if sub.Status != billing.SubActive {
		t.Fatalf("after trial %+v", sub)
	}
	trialInv := k.invoices(t, "t1")[0]
	// 5000 calls − 1000 included at R$ 0,001.
	if trialInv.Total != 4_00 {
		t.Fatalf("trial invoice %+v", trialInv)
	}
	// A month of 101 000 calls: R$ 49 + R$ 100.
	if _, err := k.b.RecordUsage(ctx, "t1", "api_calls", 101_000_000, "u2"); err != nil {
		t.Fatal(err)
	}
	sum, err := k.b.Summary(ctx, "t1")
	if err != nil || sum.Plan != "pro" || sum.Spent != 149_00 || sum.Upcoming == nil || sum.Upcoming.Total != 149_00 {
		t.Fatalf("summary %+v %v", sum, err)
	}
	k.clock.Set(sub.PeriodEnd)
	k.round(t)
	if inv := k.invoices(t, "t1")[0]; inv.Total != 149_00 || inv.Status != billing.InvoicePaid {
		t.Fatalf("month invoice %+v", inv)
	}
	if k.events.Count(billing.EventTrialWillEnd) != 1 {
		t.Fatal(k.events.Types())
	}
}

func TestNoSecondTrial(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	if _, err := k.b.Subscribe(ctx, "t1", "pro", billing.Month); err != nil {
		t.Fatal(err)
	}
	if _, err := k.b.Cancel(ctx, "t1", true); err != nil {
		t.Fatal(err)
	}
	k.round(t)
	ch, err := k.b.Subscribe(ctx, "t1", "pro", billing.Month)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Subscription.Status != billing.SubActive || ch.Subscription.TrialEnd != nil {
		t.Fatalf("second trial %+v", ch.Subscription)
	}
}

func TestChangePlanAndPreview(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	if _, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	k.clock.Advance(15 * day)
	pre, err := k.b.ChangePlan(ctx, "t1", "pro", billing.Month, billing.Preview())
	if err != nil || !pre.Preview || pre.Recurring != 49_00 || pre.Adjustment >= 0 {
		t.Fatalf("preview %+v %v", pre, err)
	}
	if sub, _ := k.b.Subscription(ctx, "t1"); sub.Plan != "basic" {
		t.Fatal("preview saved the change")
	}
	ch, err := k.b.ChangePlan(ctx, "t1", "pro", billing.Month)
	if err != nil || ch.Adjustment != pre.Adjustment {
		t.Fatalf("change %+v %v", ch, err)
	}
	if _, err := k.b.ChangePlan(ctx, "t1", "pro", billing.Month); !errors.Is(err, billing.ErrConflict) {
		t.Fatalf("same plan: %v", err)
	}
	k.clock.Advance(16 * day)
	k.round(t)
	inv := k.invoices(t, "t1")[0]
	// Half a month of basic and half of pro, about R$ 34,50.
	if inv.Total != 49_00+pre.Adjustment || inv.Total < 33_00 || inv.Total > 36_00 {
		t.Fatalf("invoice %d (adjustment %d)", inv.Total, pre.Adjustment)
	}
	// An interval change waits for the period end.
	ch, err = k.b.ChangePlan(ctx, "t1", "pro", billing.Year)
	if err != nil || ch.EffectiveAt.Before(k.clock.Now().Add(day)) {
		t.Fatalf("yearly %+v %v", ch, err)
	}
	sub, _ := k.b.Subscription(ctx, "t1")
	k.clock.Set(sub.PeriodEnd)
	k.round(t)
	sub, _ = k.b.Subscription(ctx, "t1")
	if sub.Interval != billing.Year || sub.PendingPlan != "" || !sub.PeriodEnd.Equal(sub.PeriodStart.AddDate(1, 0, 0)) {
		t.Fatalf("after interval change %+v", sub)
	}
	if _, err := k.b.ChangePlan(ctx, "t1", "free", billing.Month); err == nil {
		t.Fatal("changed to the free plan")
	}
}

func TestCancel(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	if _, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	k.clock.Advance(10 * day)
	if _, err := k.b.Cancel(ctx, "t1", false); err != nil {
		t.Fatal(err)
	}
	if _, err := k.b.Resume(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.b.Resume(ctx, "t1"); !errors.Is(err, billing.ErrState) {
		t.Fatalf("resume twice: %v", err)
	}
	if _, err := k.b.Cancel(ctx, "t1", true); err != nil {
		t.Fatal(err)
	}
	k.round(t)
	if _, err := k.b.Subscription(ctx, "t1"); !errors.Is(err, billing.ErrNotFound) {
		t.Fatalf("still subscribed: %v", err)
	}
	inv := k.invoices(t, "t1")[0]
	// Ten days of a 31-day month.
	if inv.Total < 6_00 || inv.Total > 7_00 {
		t.Fatalf("final invoice %d", inv.Total)
	}
	st, _ := k.b.StatusOf(ctx, "t1")
	if st.Plan != "free" || st.Limits["projects"] != 1 {
		t.Fatalf("status %+v", st)
	}
	if k.events.Count(billing.EventSubscriptionCanceled) != 1 {
		t.Fatal(k.events.Types())
	}
}

func TestDunning(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	if _, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	k.pay.SetNext(billing.ChargeFailed)
	k.clock.Advance(31 * day)
	k.round(t)
	c, _ := k.b.Customer(ctx, "t1")
	inv := k.invoices(t, "t1")[0]
	if c.Status != billing.CustomerPastDue || inv.Attempts != 1 || inv.LastError != "card declined" {
		t.Fatalf("after first failure %s %+v", c.Status, inv)
	}
	for i, wait := range []int{1, 3, 5, 7} {
		if res := k.round(t); res.Charged != 0 {
			t.Fatalf("retry %d charged early", i)
		}
		k.clock.Advance(time.Duration(wait) * day)
		k.round(t)
	}
	c, _ = k.b.Customer(ctx, "t1")
	inv = k.invoices(t, "t1")[0]
	if c.Status != billing.CustomerSuspended || inv.Attempts != 5 || inv.NextAttemptAt != nil || k.pay.Charges(inv.ID) != 5 {
		t.Fatalf("after retries %s %+v", c.Status, inv)
	}
	if _, err := k.b.ChangePlan(ctx, "t1", "pro", billing.Month); err != nil {
		t.Fatal(err) // allowed: suspension blocks new subscriptions only
	}
	if _, err := k.b.MarkPaid(ctx, inv.ID, "PIX 123", "admin:1"); err != nil {
		t.Fatal(err)
	}
	if c, _ = k.b.Customer(ctx, "t1"); c.Status != billing.CustomerActive {
		t.Fatalf("not reinstated: %s", c.Status)
	}
	if _, err := k.b.MarkPaid(ctx, inv.ID, "", "admin:1"); !errors.Is(err, billing.ErrState) {
		t.Fatalf("paid twice: %v", err)
	}
	k.round(t)
	if k.events.Count(billing.EventInvoicePaymentFailed) != 5 || k.events.Count(billing.EventAudit) != 1 {
		t.Fatal(k.events.Types())
	}
}

func TestWebhook(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	if _, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	k.pay.SetNext(billing.ChargePending)
	k.clock.Advance(31 * day)
	k.round(t)
	inv := k.invoices(t, "t1")[0]
	if inv.Status != billing.InvoiceOpen || inv.ProviderRef == "" || inv.PaymentURL == "" {
		t.Fatalf("pending %+v", inv)
	}
	if err := k.b.HandleWebhook(ctx, "fake", billing.WebhookRequest{Body: []byte("forged")}); !errors.Is(err, billing.ErrBadSignature) {
		t.Fatalf("forged: %v", err)
	}
	if err := k.b.HandleWebhook(ctx, "nope", billing.WebhookRequest{}); !errors.Is(err, billing.ErrNotFound) {
		t.Fatalf("unknown provider: %v", err)
	}
	k.pay.AddEvent("short", billing.WebhookEvent{ID: "e1", Kind: billing.WebhookPaid, Ref: inv.ProviderRef, Amount: inv.Total - 1, Currency: "BRL"})
	k.pay.AddEvent("ok", billing.WebhookEvent{ID: "e2", Kind: billing.WebhookPaid, Ref: inv.ProviderRef, Amount: inv.Total, Currency: "BRL"})
	k.pay.AddEvent("replay", billing.WebhookEvent{ID: "e2", Kind: billing.WebhookFailed, Ref: inv.ProviderRef})
	for _, body := range []string{"short", "ok", "replay"} {
		if err := k.b.HandleWebhook(ctx, "fake", billing.WebhookRequest{Body: []byte(body)}); err != nil {
			t.Fatal(body, err)
		}
		got, _ := k.b.Invoice(ctx, "t1", inv.ID)
		want := billing.InvoicePaid
		if body == "short" {
			want = billing.InvoiceOpen
		}
		if got.Status != want || got.Attempts != 0 {
			t.Fatalf("%s: %+v", body, got)
		}
	}
	if _, err := k.b.Invoice(ctx, "t2", inv.ID); !errors.Is(err, billing.ErrNotFound) {
		t.Fatalf("another owner read it: %v", err)
	}
	r, err := k.b.Refund(ctx, inv.ID, 5_00, "admin:1")
	if err != nil || r.Refunded != 5_00 || k.pay.Refunds[inv.ID] != 5_00 {
		t.Fatalf("refund %+v %v", r, err)
	}
	if _, err := k.b.Refund(ctx, inv.ID, 16_00, "admin:1"); err == nil {
		t.Fatal("refunded more than paid")
	}
}

func TestCouponsCreditsCharges(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	if _, err := k.b.CreateCoupon(ctx, billing.Coupon{Code: "half", PercentOff: 50, Duration: billing.CouponOnce, MaxRedemptions: 1}, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month, billing.WithCoupon("HALF")); err != nil {
		t.Fatal(err)
	}
	k.customer(t, "t2")
	if _, err := k.b.Subscribe(ctx, "t2", "basic", billing.Month, billing.WithCoupon("HALF")); err == nil {
		t.Fatal("coupon used twice")
	}
	if _, err := k.b.Subscription(ctx, "t2"); !errors.Is(err, billing.ErrNotFound) {
		t.Fatal("failed subscribe left a subscription")
	}
	for range 10 {
		_, _ = k.b.Subscribe(ctx, "t2", "basic", billing.Month, billing.WithCoupon("GUESS"))
	}
	if _, err := k.b.Subscribe(ctx, "t2", "basic", billing.Month, billing.WithCoupon("OTHER")); !errors.Is(err, billing.ErrTooManyAttempts) {
		t.Fatalf("guessing not limited: %v", err)
	}
	if _, err := k.b.GrantCredit(ctx, "t1", 3_00, "Sorry", nil, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.b.AddCharge(ctx, "t1", billing.ChargeInput{Description: "Setup", Amount: 5_00, Actor: "admin"}); err != nil {
		t.Fatal(err)
	}
	k.clock.Advance(31 * day)
	k.round(t)
	inv := k.invoices(t, "t1")[0]
	// (R$ 20 + R$ 5 setup) − 50 % − R$ 3 credit.
	if inv.Total != 9_50 || inv.Discount != 12_50 || inv.Credit != 3_00 {
		t.Fatalf("invoice %+v", inv)
	}
	k.clock.Advance(28 * day)
	k.round(t)
	if inv := k.invoices(t, "t1")[0]; inv.Total != 20_00 {
		t.Fatalf("once coupon applied again: %+v", inv)
	}
	// InvoiceNow bills pending charges at once.
	if _, err := k.b.InvoiceNow(ctx, "t1"); !errors.Is(err, billing.ErrState) {
		t.Fatalf("nothing pending: %v", err)
	}
	if _, err := k.b.AddCharge(ctx, "t1", billing.ChargeInput{Description: "Add-on", Amount: 7_00}); err != nil {
		t.Fatal(err)
	}
	now, err := k.b.InvoiceNow(ctx, "t1")
	if err != nil || now.Total != 7_00 || now.Status != billing.InvoicePaid {
		t.Fatalf("invoice now %+v %v", now, err)
	}
	if _, err := k.b.AddCharge(ctx, "t1", billing.ChargeInput{Description: "bad\nline", Amount: 1}); err == nil {
		t.Fatal("newline in description")
	}
}

func TestSpendLimitAndUsageValidation(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	if _, err := k.b.Subscribe(ctx, "t1", "pro", billing.Month); err != nil {
		t.Fatal(err)
	}
	if _, err := k.b.SetSpendLimit(ctx, "t1", 10_00); err != nil {
		t.Fatal(err)
	}
	for i, key := range []string{"a", "b", "c"} {
		if _, err := k.b.RecordUsage(ctx, "t1", "api_calls", 6_000_000, key); err != nil {
			t.Fatal(i, err)
		}
	}
	k.round(t)
	if n := k.events.Count(billing.EventSpendLimitReached); n != 1 {
		t.Fatalf("limit events %d", n)
	}
	for _, bad := range []struct {
		meter string
		milli int64
		key   string
	}{{"API", 1, "k"}, {"api_calls", 0, "k"}, {"api_calls", -1, "k"}, {"api_calls", 1, ""}, {"api_calls", 1, "a\nb"}, {"api_calls", 1 << 62, "k"}} {
		if _, err := k.b.RecordUsage(ctx, "t1", bad.meter, bad.milli, bad.key); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if _, err := k.b.RecordUsageAt(ctx, "t1", "api_calls", 1, "f", k.clock.Now().Add(time.Hour)); err == nil {
		t.Fatal("future usage")
	}
	if _, err := k.b.RecordUsage(ctx, "nobody", "api_calls", 1, "k"); !errors.Is(err, billing.ErrNotFound) {
		t.Fatalf("no customer: %v", err)
	}
}

func TestCustomers(t *testing.T) {
	k := newKit(t, billing.WithProvider())
	c := k.customer(t, "t1")
	if c.Currency != "BRL" || c.Provider != "fake" || c.Status != billing.CustomerActive {
		t.Fatalf("customer %+v", c)
	}
	again, err := k.b.EnsureCustomer(ctx, "t1", billing.CustomerInput{Name: "Ana Maria"})
	if err != nil || again.ID != c.ID || again.Name != "Ana Maria" || again.Email != c.Email {
		t.Fatalf("update %+v %v", again, err)
	}
	if _, err := k.b.EnsureCustomer(ctx, "t1", billing.CustomerInput{Currency: "USD"}); !errors.Is(err, billing.ErrConflict) {
		t.Fatalf("currency change: %v", err)
	}
	if _, err := k.b.EnsureCustomer(ctx, "t2", billing.CustomerInput{Provider: "nope"}); err == nil {
		t.Fatal("unknown provider")
	}
	for _, u := range []string{"https://evil.example/x", "javascript:alert(1)", "https://app.example.evil/x"} {
		b, _ := billing.New(billing.Config{AppURL: "https://app.example"}, billing.WithPlans(catalog()), billing.WithStore(k.store), billing.WithProvider(k.pay))
		if _, err := b.PaymentSetupURL(ctx, "t1", u, ""); err == nil {
			t.Fatalf("open redirect to %s", u)
		}
		if got, err := b.PaymentSetupURL(ctx, "t1", "https://app.example/billing", ""); err != nil || got == "" {
			t.Fatal(got, err)
		}
	}
	list, err := k.b.Customers(ctx, "", "", 10)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
}

// Rounds running at once — in one process and in two replicas sharing the
// store — issue each invoice once and charge it once.
func TestConcurrentRoundsChargeOnce(t *testing.T) {
	k := newKit(t)
	other, err := billing.New(billing.Config{}, billing.WithPlans(catalog()), billing.WithStore(k.store), billing.WithProvider(k.pay),
		billing.WithClock(k.clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	owners := []string{"a", "b", "c", "d", "e"}
	for _, o := range owners {
		k.customer(t, o)
		if _, err := k.b.Subscribe(ctx, o, "basic", billing.Month); err != nil {
			t.Fatal(err)
		}
	}
	k.clock.Advance(31 * day)
	var wg sync.WaitGroup
	for i := range 16 {
		b := k.b
		if i%2 == 1 {
			b = other
		}
		wg.Go(func() {
			if _, err := b.RunRound(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	k.round(t)
	total := 0
	for _, o := range owners {
		invs := k.invoices(t, o)
		if len(invs) != 1 || invs[0].Status != billing.InvoicePaid || k.pay.Charges(invs[0].ID) != 1 {
			t.Fatalf("%s: %d invoices, %+v", o, len(invs), invs)
		}
		total += len(invs)
	}
	if k.pay.Charges("") != total {
		t.Fatalf("%d charges for %d invoices", k.pay.Charges(""), total)
	}
	// A claimed invoice is not charged by a parallel InvoiceNow either.
	for _, o := range owners {
		if _, err := k.b.AddCharge(ctx, o, billing.ChargeInput{Description: "x", Amount: 1_00}); err != nil {
			t.Fatal(err)
		}
	}
	k.pay.SetNext(billing.ChargeFailed)
	for _, o := range owners {
		wg.Go(func() {
			if _, err := k.b.InvoiceNow(ctx, o); err != nil {
				t.Error(o, err)
			}
		})
		wg.Go(func() { _, _ = other.RunRound(ctx) })
	}
	wg.Wait()
	for _, o := range owners {
		inv := k.invoices(t, o)[0]
		if k.pay.Charges(inv.ID) != 1 || inv.Attempts != 1 {
			t.Fatalf("%s: %d charges, %+v", o, k.pay.Charges(inv.ID), inv)
		}
	}
}

func TestEventsRetry(t *testing.T) {
	fails := 2
	var mu sync.Mutex
	var got []string
	k := newKit(t, billing.WithHooks(billing.Hooks{OnEvent: func(_ context.Context, e billing.Event) error {
		mu.Lock()
		defer mu.Unlock()
		if fails > 0 {
			fails--
			if fails == 0 {
				panic("boom")
			}
			return errors.New("down")
		}
		got = append(got, e.Type)
		return nil
	}}))
	k.customer(t, "t1")
	if _, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := k.b.DeliverEvents(ctx); err != nil {
			t.Fatal(err)
		}
		k.clock.Advance(2 * time.Minute)
	}
	if len(got) != 1 || got[0] != billing.EventSubscriptionCreated {
		t.Fatalf("delivered %v", got)
	}
	evs := k.store.Events()
	if evs[0].Attempts != 2 || evs[0].DeliveredAt == nil {
		t.Fatalf("event %+v", evs[0])
	}
}

func TestStartStops(t *testing.T) {
	k := newKit(t)
	c, cancel := context.WithCancel(ctx)
	done := make(chan error)
	go func() { done <- k.b.Start(c) }()
	k.customer(t, "t1")
	if _, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for k.events.Count(billing.EventSubscriptionCreated) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if k.events.Count(billing.EventSubscriptionCreated) != 1 {
		t.Fatal("event not delivered on commit")
	}
}

func TestSetPlansAtRunTime(t *testing.T) {
	k := newKit(t)
	k.customer(t, "o1")
	if _, err := k.b.Subscribe(ctx, "o1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	// basic gets dearer, team appears and pro goes away.
	next := billing.Define(
		billing.Plan("free", billing.Default(), billing.Limits{"projects": 1}),
		billing.Plan("basic", billing.Monthly("BRL", 25_00), billing.Features("export"), billing.Limits{"projects": 3}),
		billing.Plan("team", billing.Monthly("BRL", 99_00), billing.Features("export", "sso")),
	)
	if err := k.b.SetPlans(ctx, next); err != nil {
		t.Fatal(err)
	}
	if _, ok := k.b.Plans().Get("team"); !ok {
		t.Fatal("team is not in the catalog")
	}
	if err := k.b.SetPlans(ctx, billing.Define(billing.Plan("Bad"))); err == nil {
		t.Fatal("an invalid catalog was taken")
	}
	if _, ok := k.b.Plans().Get("team"); !ok {
		t.Fatal("an invalid catalog replaced the good one")
	}

	// The subscriber keeps the old price until it moves to the new one.
	k.customer(t, "o2")
	if _, err := k.b.Subscribe(ctx, "o2", "pro", billing.Month); err == nil {
		t.Fatal("subscribed to a plan that left the catalog")
	}
	ch, err := k.b.ChangePlan(ctx, "o1", "basic", billing.Month, billing.Preview())
	if err != nil || ch.Recurring != 25_00 {
		t.Fatalf("preview of the new price: %+v %v", ch, err)
	}
	if ch, err = k.b.ChangePlan(ctx, "o1", "basic", billing.Month); err != nil || ch.Recurring != 25_00 {
		t.Fatalf("move to the new price: %+v %v", ch, err)
	}
	if _, err := k.b.ChangePlan(ctx, "o1", "basic", billing.Month); !errors.Is(err, billing.ErrConflict) {
		t.Fatalf("second move: %v", err)
	}
	ch, err = k.b.Subscribe(ctx, "o2", "team", billing.Month)
	if err != nil || ch.Recurring != 99_00 {
		t.Fatalf("subscribe to a new plan: %+v %v", ch, err)
	}
}

func TestCollectNow(t *testing.T) {
	k := newKit(t)
	k.customer(t, "t1")
	k.customer(t, "t2")
	if _, err := k.b.Subscribe(ctx, "t1", "basic", billing.Month); err != nil {
		t.Fatal(err)
	}
	k.pay.SetNext(billing.ChargeFailed)
	k.clock.Advance(31 * day)
	k.round(t)
	inv := k.invoices(t, "t1")[0]
	if inv.Status != billing.InvoiceOpen || inv.NextAttemptAt == nil {
		t.Fatalf("after the failure %+v", inv)
	}
	if _, err := k.b.Collect(ctx, "t2", inv.ID); !errors.Is(err, billing.ErrNotFound) {
		t.Fatalf("another owner's invoice: %v", err)
	}
	// The card was updated: pay now instead of waiting for the retry.
	k.pay.SetNext(billing.ChargePaid)
	got, err := k.b.Collect(ctx, "t1", inv.ID)
	if err != nil || got.Status != billing.InvoicePaid || k.pay.Charges(inv.ID) != 2 {
		t.Fatalf("collect %+v %v (charges %d)", got, err, k.pay.Charges(inv.ID))
	}
	if c, _ := k.b.Customer(ctx, "t1"); c.Status != billing.CustomerActive {
		t.Fatalf("not reinstated: %s", c.Status)
	}
	if _, err := k.b.Collect(ctx, "t1", inv.ID); !errors.Is(err, billing.ErrTooManyAttempts) && !errors.Is(err, billing.ErrState) {
		t.Fatalf("paid invoice collected again: %v", err)
	}
	k.clock.Advance(2 * time.Minute)
	if _, err := k.b.Collect(ctx, "t1", inv.ID); !errors.Is(err, billing.ErrState) {
		t.Fatalf("paid invoice: %v", err)
	}
}

func TestSetCustomerStatus(t *testing.T) {
	k := newKit(t)
	if _, err := k.b.SetCustomerStatus(ctx, "nobody", "suspended", "op"); !errors.Is(err, billing.ErrNotFound) {
		t.Fatalf("unknown customer: %v", err)
	}
	k.customer(t, "t1")
	if _, err := k.b.SetCustomerStatus(ctx, "t1", "frozen", "op"); err == nil {
		t.Fatal("invalid status accepted")
	}
	c, err := k.b.SetCustomerStatus(ctx, "t1", "suspended", "op")
	if err != nil || c.Status != "suspended" {
		t.Fatalf("suspend: %+v %v", c, err)
	}
	if st, _ := k.b.StatusOf(ctx, "t1"); st.CustomerStatus != "suspended" {
		t.Fatalf("cached status not refreshed: %+v", st)
	}
	if _, err := k.b.SetCustomerStatus(ctx, "t1", "suspended", "op"); err != nil {
		t.Fatal(err)
	}
	k.round(t)
	if n := k.events.Count(billing.EventCustomerStatus); n != 1 {
		t.Fatalf("status events %d (the repeat is a no-op)", n)
	}
	if c, _ := k.b.SetCustomerStatus(ctx, "t1", "active", "op"); c.Status != "active" {
		t.Fatalf("lift: %+v", c)
	}
}
