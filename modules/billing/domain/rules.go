package domain

import (
	"fmt"
	"net/mail"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ownerRE = regexp.MustCompile(`^[A-Za-z0-9._:@-]{1,128}$`)
	keyRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,99}$`)
	meterRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	codeRE  = regexp.MustCompile(`^[A-Z0-9_-]{3,40}$`)
)

// ValidMeter reports whether name is a meter name (api_calls).
func ValidMeter(name string) bool { return meterRE.MatchString(name) }

func oneLine(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

// plainAddress reports whether s is one e-mail address without a display
// name: a list or "Name <addr>" would reach whoever else it names.
func plainAddress(s string) bool {
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s {
		return false
	}
	at := strings.LastIndexByte(s, '@')
	return at > 0 && strings.Contains(s[at+1:], ".")
}

// ValidateCustomer checks a customer's fields.
func ValidateCustomer(c Customer) error {
	switch {
	case !ownerRE.MatchString(c.OwnerID):
		return invalid("owner id is 1 to 128 letters, digits or ._:@-")
	case !oneLine(c.Name, 200) || !oneLine(c.Email, 254) || !oneLine(c.TaxID, 32):
		return invalid("name, email or tax_id too long or with control characters")
	case c.Email != "" && !plainAddress(c.Email):
		return invalid("email is one plain e-mail address (ana@example.com)")
	case c.SpendLimit < 0 || c.SpendLimit > MaxAmount:
		return invalid("spend_limit is 0 (none) to 10^13")
	}
	if _, err := ParseCurrency(string(c.Currency)); err != nil {
		return err
	}
	return nil
}

// ValidatePrice checks a price.
func ValidatePrice(p Price) error {
	switch {
	case !keyRE.MatchString(p.Key):
		return invalid("price key is 1 to 100 lowercase letters, digits or ._:-")
	case strings.TrimSpace(p.Name) == "" || !oneLine(p.Name, 200):
		return invalid("price name is 1 to 200 characters, one line")
	case p.UnitMicros < 0:
		return invalid("unit amount is 0 or more")
	}
	if _, err := ParseCurrency(string(p.Currency)); err != nil {
		return err
	}
	switch p.Kind {
	case Recurring:
		if p.Interval != Month && p.Interval != Year {
			return invalid("a recurring price is monthly or yearly")
		}
		if p.Meter != "" {
			return invalid("only metered prices have a meter")
		}
	case OneTime:
		if p.Meter != "" || p.Interval != "" {
			return invalid("a one-time price has no meter or interval")
		}
	case Metered:
		if !meterRE.MatchString(p.Meter) {
			return invalid("meter is 1 to 64 lowercase letters, digits or _")
		}
		if p.IncludedMilli < 0 {
			return invalid("included units are 0 or more")
		}
	default:
		return invalid("kind is recurring, metered or one_time")
	}
	return nil
}

// ValidateItems checks a subscription's items against the prices.
func ValidateItems(items []Item, prices map[string]Price, cur Currency) error {
	if len(items) == 0 || len(items) > 50 {
		return invalid("a subscription has 1 to 50 items")
	}
	seen := map[string]bool{}
	for _, it := range items {
		p, ok := prices[it.PriceID]
		switch {
		case !ok:
			return invalid("price " + it.PriceID + " does not exist")
		case p.Currency != cur:
			return invalid(fmt.Sprintf("price %s is in %s, the customer pays in %s", p.Key, p.Currency, cur))
		case p.Kind == OneTime:
			return invalid("price " + p.Key + " is one-time: add it as a charge")
		case seen[it.PriceID]:
			return invalid("price " + p.Key + " appears twice")
		case it.Quantity < 1 || it.Quantity > 1_000_000:
			return invalid("quantity is 1 to 1000000")
		}
		seen[it.PriceID] = true
	}
	return nil
}

// AddPeriod moves t by n intervals keeping anchor's day of month, clamped
// to the month's last day (anchor on the 31st: Jan 31 → Feb 28 → Mar 31).
func AddPeriod(anchor time.Time, iv Interval, n int) time.Time {
	months := n
	if iv == Year {
		months = 12 * n
	}
	y, m, d := anchor.Date()
	first := time.Date(y, m+time.Month(months), 1, anchor.Hour(), anchor.Minute(), anchor.Second(), anchor.Nanosecond(), anchor.Location())
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(d, last)-1)
}

// NextPeriod is the period after the one ending at end, for a subscription
// anchored at anchor.
func NextPeriod(anchor, end time.Time, iv Interval) (time.Time, time.Time) {
	for n := 1; ; n++ {
		if next := AddPeriod(anchor, iv, n); next.After(end) {
			return end, next
		}
	}
}

// Redeemable reports whether a coupon may be applied now.
func (c Coupon) Redeemable(now time.Time) error {
	if c.ExpiresAt != nil && !now.Before(*c.ExpiresAt) {
		return ErrState.With("the coupon expired")
	}
	if c.MaxRedemptions > 0 && c.Redemptions >= c.MaxRedemptions {
		return ErrState.With("the coupon was used up")
	}
	return nil
}

// Applies reports whether the coupon still discounts a subscription that
// used it for periods periods.
func (c Coupon) Applies(periods int) bool {
	switch c.Duration {
	case CouponOnce:
		return periods < 1
	case CouponRepeating:
		return periods < c.DurationPeriods
	}
	return true
}

// Discount is the coupon's discount on subtotal (never above it; percent
// rounded half up).
func (c Coupon) Discount(subtotal int64, cur Currency) int64 {
	if subtotal <= 0 {
		return 0
	}
	if c.PercentOff > 0 {
		d, err := mulDivRound(subtotal, int64(c.PercentOff), 100)
		if err != nil {
			return 0
		}
		return min(d, subtotal)
	}
	if c.Currency != cur {
		return 0
	}
	return min(c.AmountOff, subtotal)
}

// ValidateCoupon checks a new coupon.
func ValidateCoupon(c Coupon) error {
	if !codeRE.MatchString(c.Code) {
		return invalid("code is 3 to 40 uppercase letters, digits, - or _")
	}
	switch {
	case (c.PercentOff > 0) == (c.AmountOff > 0):
		return invalid("a coupon has percent_off or amount_off")
	case c.PercentOff < 0 || c.PercentOff > 100 || c.AmountOff < 0 || c.AmountOff > MaxAmount:
		return invalid("percent_off is 1 to 100 and amount_off positive (up to 10^13)")
	case c.AmountOff > 0 && c.Currency == "":
		return invalid("amount_off needs a currency")
	}
	switch c.Duration {
	case CouponOnce, CouponForever:
	case CouponRepeating:
		if c.DurationPeriods < 1 || c.DurationPeriods > 120 {
			return invalid("duration_periods is 1 to 120")
		}
	default:
		return invalid("duration is once, repeating or forever")
	}
	if c.MaxRedemptions < 0 {
		return invalid("max_redemptions is 0 (unlimited) or more")
	}
	return nil
}

// RecurringAmount is the recurring amount of items per period.
func RecurringAmount(items []Item, prices map[string]Price) (int64, error) {
	var total int64
	for _, it := range items {
		p := prices[it.PriceID]
		if p.Kind != Recurring {
			continue
		}
		a, err := Amount(it.Quantity*1000, p.UnitMicros, p.Currency)
		if err != nil {
			return 0, err
		}
		if total, err = add(total, a); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// PeriodAmount is what a subscription costs so far in its period: the
// recurring items (none while trialing) and the usage above the included
// units.
func PeriodAmount(s Subscription, prices map[string]Price, u Usage) (int64, error) {
	var total int64
	trial := s.TrialEnd != nil && !s.PeriodEnd.After(*s.TrialEnd)
	if !trial {
		r, err := RecurringAmount(s.Items, prices)
		if err != nil {
			return 0, err
		}
		total = r
	}
	for _, it := range s.Items {
		p := prices[it.PriceID]
		if p.Kind != Metered {
			continue
		}
		a, err := Amount(max(0, u[p.Meter]-p.IncludedMilli), p.UnitMicros, p.Currency)
		if err != nil {
			return 0, err
		}
		if total, err = add(total, a); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// OverLimit reports whether a customer with a spend limit reached it.
func OverLimit(c Customer, spent int64) bool { return c.SpendLimit > 0 && spent >= c.SpendLimit }

// Draft is the input of an invoice.
type Draft struct {
	Customer     Customer
	Subscription *Subscription
	Prices       map[string]Price
	Usage        Usage
	Charges      []Charge
	Coupon       *Coupon
	Credits      []Credit
	PeriodStart  time.Time
	PeriodEnd    time.Time
	Now          time.Time
}

// Spent is how much of each credit an invoice used.
type Spent map[string]int64

// BuildInvoice computes an invoice: the recurring items of the period (none
// while trialing), metered usage above the included units, the pending
// charges (negative ones are credits), the coupon's discount and then the
// credits, earliest expiry first. Total is never negative: Balance is what
// is left to credit back when the charges exceed the rest.
func BuildInvoice(d Draft) (inv Invoice, spent Spent, balance int64, err error) {
	inv = Invoice{CustomerID: d.Customer.ID, Currency: d.Customer.Currency, PeriodStart: d.PeriodStart,
		PeriodEnd: d.PeriodEnd, Status: InvoiceDraft, CreatedAt: d.Now}
	if s := d.Subscription; s != nil {
		inv.SubscriptionID = s.ID
		trial := s.TrialEnd != nil && !d.PeriodEnd.After(*s.TrialEnd)
		for _, it := range s.Items {
			p := d.Prices[it.PriceID]
			switch p.Kind {
			case Recurring:
				if trial {
					continue
				}
				a, err := Amount(it.Quantity*1000, p.UnitMicros, p.Currency)
				if err != nil {
					return inv, nil, 0, err
				}
				desc := p.Name
				if it.Quantity > 1 {
					desc = fmt.Sprintf("%s × %d", p.Name, it.Quantity)
				}
				inv.Lines = append(inv.Lines, Line{Description: desc, PriceID: p.ID, QuantityMilli: it.Quantity * 1000,
					UnitMicros: p.UnitMicros, Amount: a})
			case Metered:
				used := d.Usage[p.Meter]
				billable := max(0, used-p.IncludedMilli)
				a, err := Amount(billable, p.UnitMicros, p.Currency)
				if err != nil {
					return inv, nil, 0, err
				}
				desc := p.Name
				if p.Unit != "" {
					desc = fmt.Sprintf("%s (%s %s)", p.Name, FormatMilli(used), p.Unit)
				}
				inv.Lines = append(inv.Lines, Line{Description: desc, PriceID: p.ID, Meter: p.Meter, QuantityMilli: billable,
					UnitMicros: p.UnitMicros, Amount: a})
			}
		}
	}
	for _, c := range d.Charges {
		inv.Lines = append(inv.Lines, Line{Description: c.Description, PriceID: c.PriceID, QuantityMilli: 1000, Amount: c.Amount})
	}
	for _, l := range inv.Lines {
		if inv.Subtotal, err = add(inv.Subtotal, l.Amount); err != nil {
			return inv, nil, 0, err
		}
	}
	if d.Coupon != nil && d.Subscription != nil && d.Coupon.Applies(d.Subscription.CouponPeriods) {
		inv.Discount = d.Coupon.Discount(inv.Subtotal, inv.Currency)
	}
	due := inv.Subtotal - inv.Discount
	if due < 0 {
		balance, due = -due, 0
	}
	spent = Spent{}
	credits := append([]Credit(nil), d.Credits...)
	sort.SliceStable(credits, func(i, j int) bool { return expiresBefore(credits[i], credits[j]) })
	for _, c := range credits {
		if due == 0 {
			break
		}
		if c.Currency != inv.Currency || c.Remaining <= 0 || (c.ExpiresAt != nil && !d.Now.Before(*c.ExpiresAt)) {
			continue
		}
		use := min(c.Remaining, due)
		spent[c.ID] = use
		inv.Credit += use
		due -= use
	}
	inv.Total = due
	return inv, spent, balance, nil
}

func expiresBefore(a, b Credit) bool {
	switch {
	case a.ExpiresAt == nil:
		return false
	case b.ExpiresAt == nil:
		return true
	}
	return a.ExpiresAt.Before(*b.ExpiresAt)
}

// Prorate is the charge (positive) or credit (negative) of changing a
// recurring amount from oldAmount to newAmount at now, for the rest of the
// period: (new − old) × left / total, rounded half away from zero.
func Prorate(oldAmount, newAmount int64, start, end, now time.Time) (int64, error) {
	total, left := end.Sub(start), end.Sub(now)
	if total <= 0 || left <= 0 {
		return 0, nil
	}
	left = min(left, total)
	diff, err := sub(newAmount, oldAmount)
	if err != nil {
		return 0, err
	}
	return mulDivRound(diff, int64(left/time.Second), int64(total/time.Second))
}

// ArrearsAdjustment corrects an in-arrears invoice when the recurring
// amount changes from oldAmount to newAmount at now: the period end bills
// the new amount for the whole period, so the elapsed part is credited
// (upgrade) or charged (downgrade) at the difference.
func ArrearsAdjustment(oldAmount, newAmount int64, start, end, now time.Time) (int64, error) {
	total, used := end.Sub(start), now.Sub(start)
	if total <= 0 || used <= 0 {
		return 0, nil
	}
	used = min(used, total)
	diff, err := sub(oldAmount, newAmount)
	if err != nil {
		return 0, err
	}
	return mulDivRound(diff, int64(used/time.Second), int64(total/time.Second))
}

// RetryDays are the default payment retries after the first failure, in days.
var RetryDays = []int{1, 3, 5, 7}

// NextAttempt is when to retry after attempts failed ones, following days;
// final is true when no retry is left (the customer is then suspended).
func NextAttempt(days []int, attempts int, from time.Time) (time.Time, bool) {
	if attempts < 1 || attempts > len(days) {
		return time.Time{}, true
	}
	return from.AddDate(0, 0, days[attempts-1]), false
}

// InvoiceNumber is the number of the n-th invoice of a year ("INV-2026-000042").
func InvoiceNumber(prefix string, year, n int) string {
	return fmt.Sprintf("%s-%d-%06d", prefix, year, n)
}
