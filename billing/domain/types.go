package domain

import (
	"errors"
	"net/http"
	"time"
)

// Error is an error with an HTTP status and a stable code (nitro renders
// StatusCode/Body).
type Error struct {
	Status  int
	Code    string
	Message string
	// Plan, on PLAN_* errors, is the cheapest plan that allows the request.
	Plan string
}

func (e *Error) Error() string   { return e.Message }
func (e *Error) StatusCode() int { return e.Status }
func (e *Error) Body() any {
	b := map[string]string{"error": e.Message, "code": e.Code}
	if e.Plan != "" {
		b["plan"] = e.Plan
	}
	return b
}

// Is matches errors with the same code.
func (e *Error) Is(target error) bool {
	var t *Error
	return errors.As(target, &t) && t.Code == e.Code
}

// With returns a copy of e with msg.
func (e *Error) With(msg string) *Error {
	c := *e
	c.Message = msg
	return &c
}

// Stable error codes.
var (
	ErrInvalidInput        = &Error{Status: http.StatusUnprocessableEntity, Code: "INVALID_INPUT", Message: "invalid input"}
	ErrNotFound            = &Error{Status: http.StatusNotFound, Code: "NOT_FOUND", Message: "not found"}
	ErrConflict            = &Error{Status: http.StatusConflict, Code: "CONFLICT", Message: "conflict"}
	ErrState               = &Error{Status: http.StatusConflict, Code: "INVALID_STATE", Message: "not allowed in the current state"}
	ErrNoPaymentMethod     = &Error{Status: http.StatusConflict, Code: "NO_PAYMENT_METHOD", Message: "no payment method"}
	ErrBadSignature        = &Error{Status: http.StatusUnauthorized, Code: "BAD_SIGNATURE", Message: "bad webhook signature"}
	ErrUnauthenticated     = &Error{Status: http.StatusUnauthorized, Code: "UNAUTHENTICATED", Message: "authentication required"}
	ErrForbidden           = &Error{Status: http.StatusForbidden, Code: "FORBIDDEN", Message: "forbidden"}
	ErrPaymentRequired     = &Error{Status: http.StatusPaymentRequired, Code: "PAYMENT_REQUIRED", Message: "the account is suspended for lack of payment"}
	ErrPlanUpgrade         = &Error{Status: http.StatusForbidden, Code: "PLAN_UPGRADE_REQUIRED", Message: "the plan does not include this feature"}
	ErrPlanLimit           = &Error{Status: http.StatusForbidden, Code: "PLAN_LIMIT_REACHED", Message: "the plan's limit was reached"}
	ErrTooManyAttempts     = &Error{Status: http.StatusTooManyRequests, Code: "TOO_MANY_ATTEMPTS", Message: "too many attempts, try again later"}
	ErrProviderUnavailable = &Error{Status: http.StatusBadGateway, Code: "PROVIDER_UNAVAILABLE", Message: "the payment provider failed"}
)

func invalid(msg string) *Error { return ErrInvalidInput.With(msg) }

// Invalid is an INVALID_INPUT error with msg.
func Invalid(msg string) *Error { return invalid(msg) }

// Intervals of recurring prices.
type Interval string

const (
	Month Interval = "month"
	Year  Interval = "year"
)

// Customer statuses.
const (
	CustomerActive    = "active"
	CustomerPastDue   = "past_due"  // an invoice failed; retries go on
	CustomerSuspended = "suspended" // the retries ended
)

// Customer is who pays: one per owner (a tenant or an account, Config.Owner).
type Customer struct {
	ID       string   `json:"id"`
	OwnerID  string   `json:"owner_id"`
	Name     string   `json:"name"`
	Email    string   `json:"email"`
	Currency Currency `json:"currency"`
	TaxID    string   `json:"tax_id,omitempty"`
	Status   string   `json:"status"`
	// SpendLimit caps the usage of a period, in minor units (0 = none).
	SpendLimit int64 `json:"spend_limit"`
	// Provider and ProviderID: the customer at the payment provider.
	Provider   string    `json:"provider,omitempty"`
	ProviderID string    `json:"-"`
	CreatedAt  time.Time `json:"created_at"`
}

// Price kinds.
const (
	Recurring = "recurring" // a fixed amount per period
	Metered   = "metered"   // per unit of a meter's usage in the period
	OneTime   = "one_time"  // charged once on the next invoice
)

// Price is what something costs. Key is stable across versions
// ("plan:pro:month", "meter:pro:api_calls"); a new amount makes a new
// price and archives the old one, which subscriptions keep until changed.
type Price struct {
	ID       string   `json:"id"`
	Key      string   `json:"key"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Currency Currency `json:"currency"`
	Interval Interval `json:"interval,omitempty"`
	// UnitMicros is the price of one unit (recurring: of the period) in
	// millionths of the major unit.
	UnitMicros int64 `json:"unit_micros"`
	// Meter and Unit name the usage a metered price charges.
	Meter string `json:"meter,omitempty"`
	Unit  string `json:"unit,omitempty"`
	// IncludedMilli units of the meter are free each period.
	IncludedMilli int64     `json:"included_milli,omitempty"`
	Active        bool      `json:"active"`
	CreatedAt     time.Time `json:"created_at"`
}

// Subscription statuses.
const (
	SubTrialing = "trialing"
	SubActive   = "active"
	SubCanceled = "canceled"
)

// Item is one price of a subscription with its quantity (recurring: how
// many seats; metered: 1).
type Item struct {
	PriceID  string `json:"price_id"`
	Quantity int64  `json:"quantity"`
}

// Subscription bills a customer every period for a plan's prices, in
// arrears: the recurring amount and the usage at the end of the period.
type Subscription struct {
	ID         string   `json:"id"`
	CustomerID string   `json:"customer_id"`
	Plan       string   `json:"plan"`
	Interval   Interval `json:"interval"`
	Items      []Item   `json:"items"`
	Status     string   `json:"status"`
	// Anchor is the first period's start: periods keep its day of month.
	Anchor            time.Time  `json:"anchor"`
	PeriodStart       time.Time  `json:"period_start"`
	PeriodEnd         time.Time  `json:"period_end"`
	TrialEnd          *time.Time `json:"trial_end,omitempty"`
	CancelAtPeriodEnd bool       `json:"cancel_at_period_end"`
	CanceledAt        *time.Time `json:"canceled_at,omitempty"`
	CouponID          string     `json:"coupon_id,omitempty"`
	// CouponPeriods counts the periods the coupon already discounted.
	CouponPeriods int `json:"coupon_periods"`
	// PendingPlan and PendingInterval take effect at the period end (an
	// interval change).
	PendingPlan     string   `json:"pending_plan,omitempty"`
	PendingInterval Interval `json:"pending_interval,omitempty"`
	// TrialNoticeSent: subscription.trial_will_end went out.
	TrialNoticeSent bool      `json:"-"`
	CreatedAt       time.Time `json:"created_at"`
}

// Invoice statuses.
const (
	InvoiceDraft         = "draft"
	InvoiceOpen          = "open"
	InvoicePaid          = "paid"
	InvoiceVoid          = "void"
	InvoiceUncollectible = "uncollectible"
)

// Line is one charge of an invoice.
type Line struct {
	Description   string `json:"description"`
	PriceID       string `json:"price_id,omitempty"`
	Meter         string `json:"meter,omitempty"`
	QuantityMilli int64  `json:"quantity_milli"`
	UnitMicros    int64  `json:"unit_micros,omitempty"`
	Amount        int64  `json:"amount"`
}

// Invoice is what a customer owes. Amounts in minor units.
type Invoice struct {
	ID             string    `json:"id"`
	Number         string    `json:"number"`
	CustomerID     string    `json:"customer_id"`
	SubscriptionID string    `json:"subscription_id,omitempty"`
	Currency       Currency  `json:"currency"`
	PeriodStart    time.Time `json:"period_start"`
	PeriodEnd      time.Time `json:"period_end"`
	Lines          []Line    `json:"lines"`
	Subtotal       int64     `json:"subtotal"`
	Discount       int64     `json:"discount"`
	Credit         int64     `json:"credit"`
	Total          int64     `json:"total"`
	// Refunded is how much of a paid invoice went back.
	Refunded int64      `json:"refunded,omitempty"`
	Status   string     `json:"status"`
	DueAt    time.Time  `json:"due_at"`
	PaidAt   *time.Time `json:"paid_at,omitempty"`
	// Attempts counts failed payment attempts; NextAttemptAt is the next.
	Attempts      int        `json:"attempts"`
	NextAttemptAt *time.Time `json:"next_attempt_at,omitempty"`
	ProviderRef   string     `json:"-"`
	PaymentURL    string     `json:"payment_url,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// Charge is a pending one-time amount (a one-time price, a proration, an
// adjustment) that goes on the customer's next invoice. Negative = credit.
type Charge struct {
	ID          string    `json:"id"`
	CustomerID  string    `json:"customer_id"`
	Description string    `json:"description"`
	Amount      int64     `json:"amount"`
	PriceID     string    `json:"price_id,omitempty"`
	InvoiceID   string    `json:"invoice_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// Coupon durations.
const (
	CouponOnce      = "once"
	CouponRepeating = "repeating"
	CouponForever   = "forever"
)

// Coupon discounts invoices: a percentage or a fixed amount.
type Coupon struct {
	ID              string     `json:"id"`
	Code            string     `json:"code"`
	PercentOff      int        `json:"percent_off,omitempty"`
	AmountOff       int64      `json:"amount_off,omitempty"`
	Currency        Currency   `json:"currency,omitempty"`
	Duration        string     `json:"duration"`
	DurationPeriods int        `json:"duration_periods,omitempty"`
	MaxRedemptions  int        `json:"max_redemptions,omitempty"`
	Redemptions     int        `json:"redemptions"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// Credit is prepaid or granted money that pays invoices first.
type Credit struct {
	ID         string     `json:"id"`
	CustomerID string     `json:"customer_id"`
	Currency   Currency   `json:"currency"`
	Amount     int64      `json:"amount"`
	Remaining  int64      `json:"remaining"`
	Reason     string     `json:"reason"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// Usage is the metered quantity of a period by meter, in milli-units.
type Usage map[string]int64
