package billing

import "github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"

// The domain's types, re-exported.
type (
	Currency     = domain.Currency
	Interval     = domain.Interval
	Customer     = domain.Customer
	Price        = domain.Price
	Item         = domain.Item
	Subscription = domain.Subscription
	Invoice      = domain.Invoice
	Line         = domain.Line
	Charge       = domain.Charge
	Coupon       = domain.Coupon
	Credit       = domain.Credit
	Usage        = domain.Usage
	Error        = domain.Error
)

// Intervals.
const (
	Month = domain.Month
	Year  = domain.Year
)

// Statuses.
const (
	CustomerActive    = domain.CustomerActive
	CustomerPastDue   = domain.CustomerPastDue
	CustomerSuspended = domain.CustomerSuspended

	SubTrialing = domain.SubTrialing
	SubActive   = domain.SubActive
	SubCanceled = domain.SubCanceled

	InvoiceOpen          = domain.InvoiceOpen
	InvoicePaid          = domain.InvoicePaid
	InvoiceVoid          = domain.InvoiceVoid
	InvoiceUncollectible = domain.InvoiceUncollectible

	CouponOnce      = domain.CouponOnce
	CouponRepeating = domain.CouponRepeating
	CouponForever   = domain.CouponForever
)

// Stable error codes (see domain).
var (
	ErrInvalidInput        = domain.ErrInvalidInput
	ErrNotFound            = domain.ErrNotFound
	ErrConflict            = domain.ErrConflict
	ErrState               = domain.ErrState
	ErrNoPaymentMethod     = domain.ErrNoPaymentMethod
	ErrBadSignature        = domain.ErrBadSignature
	ErrUnauthenticated     = domain.ErrUnauthenticated
	ErrForbidden           = domain.ErrForbidden
	ErrPaymentRequired     = domain.ErrPaymentRequired
	ErrPlanUpgrade         = domain.ErrPlanUpgrade
	ErrPlanLimit           = domain.ErrPlanLimit
	ErrTooManyAttempts     = domain.ErrTooManyAttempts
	ErrProviderUnavailable = domain.ErrProviderUnavailable
	ErrOverflow            = domain.ErrOverflow
)

// MaxAmount caps every amount entered (charges, credits, spend limits,
// coupons), in minor units.
const MaxAmount = domain.MaxAmount
