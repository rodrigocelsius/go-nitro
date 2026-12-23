package domain

import (
	"errors"
	"math"
	"testing"
	"time"
)

var (
	t0  = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end = t0.AddDate(0, 1, 0)
)

func prices() map[string]Price {
	return map[string]Price{
		"pro":     {ID: "pro", Key: "plan:pro:month", Name: "Pro", Kind: Recurring, Interval: Month, Currency: "BRL", UnitMicros: 99_000_000, Active: true},
		"compute": {ID: "compute", Key: "meter:pro:compute", Name: "Compute", Kind: Metered, Currency: "BRL", UnitMicros: 150_000, Meter: "compute_hours", Unit: "h", IncludedMilli: 100_000, Active: true},
		"usd":     {ID: "usd", Key: "plan:usd:month", Name: "USD", Kind: Recurring, Interval: Month, Currency: "USD", UnitMicros: 1_000_000, Active: true},
	}
}

func TestAmountAndFormat(t *testing.T) {
	for _, c := range []struct {
		q, micros int64
		cur       Currency
		want      int64
	}{
		{3_000, 150_000, "BRL", 45},         // 3 × R$ 0,15
		{500, 15, "BRL", 0},                 // half of 0,0015 cents
		{1_000, 5_000, "BRL", 1},            // 0,5 cent rounds up
		{1_000, -5_000, "BRL", -1},          // and away from zero
		{1_500, 2_000_000, "BRL", 300},      // 1.5 × R$ 2,00
		{1_000, 1_500_000, "JPY", 2},        // ¥1.5 → 2 (no minor unit)
		{1_000, 1_234_500, "KWD", 1235},     // 3 decimals
		{100_000_000, 1_000, "BRL", 100_00}, // 100k calls at R$ 0,001
	} {
		if got, err := Amount(c.q, c.micros, c.cur); err != nil || got != c.want {
			t.Errorf("Amount(%d, %d, %s) = %d, %v; want %d", c.q, c.micros, c.cur, got, err, c.want)
		}
	}
	if _, err := Amount(math.MaxInt64, math.MaxInt64, "JPY"); !errors.Is(err, ErrOverflow) {
		t.Fatal("overflow not reported")
	}
	if Format("BRL", 123456) != "BRL 1234.56" || Format("USD", -5) != "USD -0.05" || Format("JPY", 1500) != "JPY 1500" || Format("KWD", 1005) != "KWD 1.005" {
		t.Fatal(Format("BRL", 123456), Format("USD", -5), Format("JPY", 1500), Format("KWD", 1005))
	}
	if FormatMilli(1_500) != "1.5" || FormatMilli(3_000) != "3" || FormatMilli(1) != "0.001" {
		t.Fatal(FormatMilli(1_500), FormatMilli(1))
	}
	if m, _ := MicrosOf(49_00, "BRL"); m != 49_000_000 {
		t.Fatal(m)
	}
	if _, err := ParseCurrency("reais"); err == nil {
		t.Fatal("bad currency")
	}
}

func TestValidation(t *testing.T) {
	if err := ValidatePrice(Price{Key: "meter:x", Name: "X", Kind: Metered, Currency: "BRL", Meter: "Bad-Meter"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("bad meter accepted")
	}
	if err := ValidatePrice(Price{Key: "plan:pro", Name: "Pro", Kind: Recurring, Currency: "BRL", UnitMicros: 1}); err == nil {
		t.Fatal("recurring without interval accepted")
	}
	if err := ValidatePrice(Price{Key: "plan:pro", Name: "Pro", Kind: Recurring, Interval: Year, Currency: "BRL", UnitMicros: 1}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateItems([]Item{{PriceID: "usd", Quantity: 1}}, prices(), "BRL"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("currency mismatch accepted")
	}
	if err := ValidateItems([]Item{{PriceID: "pro", Quantity: 1}, {PriceID: "pro", Quantity: 1}}, prices(), "BRL"); err == nil {
		t.Fatal("duplicate accepted")
	}
	if err := ValidateCoupon(Coupon{Code: "HALF", PercentOff: 50, Duration: CouponRepeating}); err == nil {
		t.Fatal("repeating without periods accepted")
	}
	if err := ValidateCoupon(Coupon{Code: "half", PercentOff: 50, Duration: CouponOnce}); err == nil {
		t.Fatal("lower-case code accepted")
	}
	if err := ValidateCustomer(Customer{OwnerID: "org 1", Currency: "BRL"}); err == nil {
		t.Fatal("space in owner id accepted")
	}
	if err := ValidateCustomer(Customer{OwnerID: "org1", Name: "a\r\nb", Currency: "BRL"}); err == nil {
		t.Fatal("CRLF in name accepted")
	}
	for _, e := range []string{"a@b", "evil@example.net, ana@example.com", "Ana <ana@example.com>", "ana@example.com%0d%0aBcc:x@y.z", "ana", "@example.com"} {
		if err := ValidateCustomer(Customer{OwnerID: "org1", Email: e, Currency: "BRL"}); err == nil {
			t.Errorf("e-mail %q accepted", e)
		}
	}
	if err := ValidateCustomer(Customer{OwnerID: "org1", Email: "ana+billing@example.com.br", Currency: "BRL"}); err != nil {
		t.Errorf("plain e-mail refused: %v", err)
	}
}

func TestBuildInvoice(t *testing.T) {
	sub := &Subscription{ID: "s1", Items: []Item{{PriceID: "pro", Quantity: 2}, {PriceID: "compute", Quantity: 1}}}
	exp := t0.AddDate(0, 2, 0)
	inv, spent, bal, err := BuildInvoice(Draft{
		Customer: Customer{ID: "c1", Currency: "BRL"}, Subscription: sub, Prices: prices(),
		Usage:   Usage{"compute_hours": 130_000},
		Charges: []Charge{{ID: "ch1", Description: "Setup", Amount: 1000}},
		Coupon:  &Coupon{PercentOff: 10, Duration: CouponOnce},
		Credits: []Credit{{ID: "late", Currency: "BRL", Remaining: 10_000}, {ID: "soon", Currency: "BRL", Remaining: 500, ExpiresAt: &exp},
			{ID: "usd", Currency: "USD", Remaining: 99_999}},
		PeriodStart: t0, PeriodEnd: end, Now: end,
	})
	if err != nil || bal != 0 {
		t.Fatal(err, bal)
	}
	// 2 × 99,00 + 30 h × 0,15 + 10,00 = 212,50
	if inv.Subtotal != 21250 || inv.Discount != 2125 || len(inv.Lines) != 3 || inv.Lines[1].Description != "Compute (130 h)" {
		t.Fatalf("subtotal %d discount %d lines %+v", inv.Subtotal, inv.Discount, inv.Lines)
	}
	if inv.Credit != 10_500 || spent["soon"] != 500 || spent["late"] != 10_000 || spent["usd"] != 0 {
		t.Fatalf("credits %d %v", inv.Credit, spent)
	}
	if inv.Total != 21250-2125-10500 {
		t.Fatalf("total %d", inv.Total)
	}
	sub.CouponPeriods = 1
	trialEnd := end
	sub.TrialEnd = &trialEnd
	inv, _, _, _ = BuildInvoice(Draft{Customer: Customer{ID: "c1", Currency: "BRL"}, Subscription: sub, Prices: prices(),
		Coupon: &Coupon{PercentOff: 10, Duration: CouponOnce}, PeriodStart: t0, PeriodEnd: end, Now: end})
	if inv.Subtotal != 0 || inv.Discount != 0 || inv.Total != 0 {
		t.Fatalf("trial %+v", inv)
	}
	// More credited back than charged: the rest is a balance.
	inv, _, bal, _ = BuildInvoice(Draft{Customer: Customer{ID: "c1", Currency: "BRL"}, Charges: []Charge{{Amount: -700}, {Amount: 200}}, Now: end})
	if inv.Total != 0 || bal != 500 {
		t.Fatalf("negative %+v balance %d", inv, bal)
	}
}

func TestCouponRules(t *testing.T) {
	c := Coupon{AmountOff: 5000, Currency: "BRL", Duration: CouponRepeating, DurationPeriods: 2, MaxRedemptions: 1, Redemptions: 1}
	if !c.Applies(1) || c.Applies(2) || c.Discount(3000, "BRL") != 3000 || c.Discount(3000, "USD") != 0 {
		t.Fatal("coupon")
	}
	if err := c.Redeemable(t0); !errors.Is(err, ErrState) {
		t.Fatal("used-up coupon redeemable")
	}
	if (Coupon{PercentOff: 100}).Discount(999, "BRL") != 999 || (Coupon{PercentOff: 33}).Discount(1, "BRL") != 0 {
		t.Fatal("percent")
	}
}

func TestProrateAndDunning(t *testing.T) {
	mid := t0.Add(end.Sub(t0) / 2)
	if got, _ := Prorate(10000, 20000, t0, end, mid); got != 5000 {
		t.Fatalf("upgrade %d", got)
	}
	if got, _ := Prorate(20000, 10000, t0, end, mid); got != -5000 {
		t.Fatalf("downgrade %d", got)
	}
	if got, _ := Prorate(1, 2, t0, end, end); got != 0 {
		t.Fatal("after the period")
	}
	if got, _ := ArrearsAdjustment(10000, 20000, t0, end, mid); got != -5000 {
		t.Fatalf("arrears upgrade %d", got)
	}
	if got, _ := ArrearsAdjustment(20000, 10000, t0, end, mid); got != 5000 {
		t.Fatalf("arrears downgrade %d", got)
	}
	if _, err := Prorate(math.MinInt64, math.MaxInt64, t0, end, mid); !errors.Is(err, ErrOverflow) {
		t.Fatal("overflow")
	}
	at, final := NextAttempt(RetryDays, 1, t0)
	if final || !at.Equal(t0.AddDate(0, 0, 1)) {
		t.Fatal("first retry")
	}
	if _, final := NextAttempt(RetryDays, len(RetryDays)+1, t0); !final {
		t.Fatal("no retry left")
	}
}

func TestSpendLimit(t *testing.T) {
	s := Subscription{Items: []Item{{PriceID: "pro", Quantity: 1}, {PriceID: "compute", Quantity: 1}}, PeriodEnd: end}
	spent, err := PeriodAmount(s, prices(), Usage{"compute_hours": 200_000})
	if err != nil || spent != 9900+1500 {
		t.Fatalf("spent %d %v", spent, err)
	}
	if !OverLimit(Customer{SpendLimit: 10000}, spent) || OverLimit(Customer{}, spent) {
		t.Fatal("limit")
	}
}

func TestPeriods(t *testing.T) {
	jan31 := time.Date(2027, 1, 31, 10, 0, 0, 0, time.UTC)
	want := []string{"2027-02-28", "2027-03-31", "2027-04-30"}
	for i, w := range want {
		if got := AddPeriod(jan31, Month, i+1).Format("2006-01-02"); got != w {
			t.Errorf("month %d: %s, want %s", i+1, got, w)
		}
	}
	feb29 := time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC)
	if got := AddPeriod(feb29, Year, 1).Format("2006-01-02"); got != "2029-02-28" {
		t.Fatal(got)
	}
	if got := AddPeriod(feb29, Year, 4).Format("2006-01-02"); got != "2032-02-29" {
		t.Fatal(got)
	}
	s, e := NextPeriod(jan31, AddPeriod(jan31, Month, 1), Month)
	if !s.Equal(AddPeriod(jan31, Month, 1)) || e.Format("2006-01-02") != "2027-03-31" {
		t.Fatal(s, e)
	}
}

// FuzzInvoice: the lines add up to the subtotal; the total is never
// negative and never above subtotal − discount; credits never go below 0.
func FuzzInvoice(f *testing.F) {
	f.Add(int64(2), int64(130_000), int64(1000), int64(-500), 10, int64(10_000), int64(500))
	f.Add(int64(1), int64(0), int64(0), int64(0), 0, int64(0), int64(0))
	f.Add(int64(1_000_000), int64(math.MaxInt32), int64(math.MaxInt32), int64(-math.MaxInt32), 100, int64(1), int64(math.MaxInt32))
	f.Fuzz(func(t *testing.T, qty, usage, charge, refund int64, pct int, credit1, credit2 int64) {
		qty = 1 + abs(qty)%1_000_000
		pct = int(abs(int64(pct)) % 101)
		d := Draft{
			Customer:     Customer{ID: "c", Currency: "BRL"},
			Subscription: &Subscription{Items: []Item{{PriceID: "pro", Quantity: qty}, {PriceID: "compute", Quantity: 1}}},
			Prices:       prices(), Usage: Usage{"compute_hours": abs(usage)},
			Charges:     []Charge{{Amount: charge}, {Amount: refund}},
			Credits:     []Credit{{ID: "a", Currency: "BRL", Remaining: abs(credit1)}, {ID: "b", Currency: "BRL", Remaining: abs(credit2)}},
			PeriodStart: t0, PeriodEnd: end, Now: end,
		}
		if pct > 0 {
			d.Coupon = &Coupon{PercentOff: pct, Duration: CouponForever}
		}
		inv, spent, bal, err := BuildInvoice(d)
		if err != nil {
			if !errors.Is(err, ErrOverflow) {
				t.Fatal(err)
			}
			return
		}
		var sum int64
		for _, l := range inv.Lines {
			sum += l.Amount
		}
		if sum != inv.Subtotal {
			t.Fatalf("lines %d ≠ subtotal %d", sum, inv.Subtotal)
		}
		if inv.Total < 0 || inv.Discount < 0 || inv.Discount > max(0, inv.Subtotal) || bal < 0 {
			t.Fatalf("total %d discount %d balance %d", inv.Total, inv.Discount, bal)
		}
		if inv.Total+inv.Credit-bal != inv.Subtotal-inv.Discount {
			t.Fatalf("total %d + credit %d − balance %d ≠ %d", inv.Total, inv.Credit, bal, inv.Subtotal-inv.Discount)
		}
		for _, c := range d.Credits {
			if spent[c.ID] < 0 || spent[c.ID] > c.Remaining {
				t.Fatalf("credit %s used %d of %d", c.ID, spent[c.ID], c.Remaining)
			}
		}
	})
}

// FuzzProrateRoundTrip: upgrading and downgrading back at the same instant
// makes no money, and a proration never exceeds the difference.
func FuzzProrateRoundTrip(f *testing.F) {
	f.Add(int64(4900), int64(9900), int64(1000))
	f.Add(int64(0), int64(1), int64(0))
	f.Fuzz(func(t *testing.T, a, b, at int64) {
		a, b = abs(a)%(1<<40), abs(b)%(1<<40)
		now := t0.Add(time.Duration(abs(at)%int64(end.Sub(t0)/time.Second)) * time.Second)
		up, err1 := Prorate(a, b, t0, end, now)
		down, err2 := Prorate(b, a, t0, end, now)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if up+down != 0 {
			t.Fatalf("round trip %d + %d", up, down)
		}
		if abs(up) > abs(b-a) {
			t.Fatalf("proration %d above the difference %d", up, b-a)
		}
		// In arrears the same change is credited or charged on the elapsed
		// part instead: together they cover the period's difference.
		adj, _ := ArrearsAdjustment(a, b, t0, end, now)
		if d := adj - up + (b - a); d > 1 || d < -1 {
			t.Fatalf("arrears %d − prorate %d + %d ≠ 0", adj, up, b-a)
		}
	})
}

func abs(x int64) int64 {
	if x < 0 {
		if x == math.MinInt64 {
			return math.MaxInt64
		}
		return -x
	}
	return x
}
