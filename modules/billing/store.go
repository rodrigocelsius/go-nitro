package billing

import (
	"context"
	"encoding/json"
	"time"
)

// Store persists billing. Lookups of a missing row return ErrNotFound
// (errors.Is). Methods called inside InTx join its transaction.
// billingtest.StoreSuite checks an implementation.
type Store interface {
	// InTx runs fn in one transaction; nested calls join it, as does the
	// app's own transaction in ctx (domain.Transactor).
	InTx(ctx context.Context, fn func(ctx context.Context) error) error

	CreateCustomer(ctx context.Context, c *Customer) error // ErrConflict when the owner has one
	UpdateCustomer(ctx context.Context, c *Customer) error
	Customer(ctx context.Context, id string) (*Customer, error)
	CustomerByOwner(ctx context.Context, ownerID string) (*Customer, error)
	CustomerByProvider(ctx context.Context, provider, providerID string) (*Customer, error)
	// Customers lists customers by creation, after the cursor (a customer
	// id; "" = first page), in a status ("" = any).
	Customers(ctx context.Context, status, after string, limit int) ([]*Customer, error)

	CreatePrice(ctx context.Context, p *Price) error
	UpdatePrice(ctx context.Context, p *Price) error
	Price(ctx context.Context, id string) (*Price, error)
	// PriceByKey is the active price of key in currency.
	PriceByKey(ctx context.Context, key string, cur Currency) (*Price, error)
	Prices(ctx context.Context, activeOnly bool) ([]*Price, error)

	CreateSubscription(ctx context.Context, s *Subscription) error
	UpdateSubscription(ctx context.Context, s *Subscription) error
	Subscription(ctx context.Context, id string) (*Subscription, error)
	// Subscriptions lists the customer's subscriptions, newest first.
	Subscriptions(ctx context.Context, customerID string) ([]*Subscription, error)
	// CurrentSubscription is the customer's subscription that is not canceled.
	CurrentSubscription(ctx context.Context, customerID string) (*Subscription, error)
	// DueSubscriptions are not-canceled subscriptions whose period ended by now.
	DueSubscriptions(ctx context.Context, now time.Time, limit int) ([]*Subscription, error)
	// TrialsEnding are trialing subscriptions whose trial ends by before and
	// whose notice was not sent.
	TrialsEnding(ctx context.Context, before time.Time, limit int) ([]*Subscription, error)

	// AddUsage records usage; false when key was already recorded for the
	// customer (idempotency).
	AddUsage(ctx context.Context, customerID, meter string, milli int64, at time.Time, key string) (bool, error)
	// UsageBetween sums the customer's usage per meter in [from, to).
	UsageBetween(ctx context.Context, customerID string, from, to time.Time) (Usage, error)

	AddCharge(ctx context.Context, c *Charge) error
	// PendingCharges are the customer's charges not on an invoice yet.
	PendingCharges(ctx context.Context, customerID string) ([]*Charge, error)
	BillCharges(ctx context.Context, ids []string, invoiceID string) error

	CreateCoupon(ctx context.Context, c *Coupon) error // ErrConflict on a used code
	UpdateCoupon(ctx context.Context, c *Coupon) error
	Coupon(ctx context.Context, id string) (*Coupon, error)
	CouponByCode(ctx context.Context, code string) (*Coupon, error)
	Coupons(ctx context.Context) ([]*Coupon, error)
	// RedeemCoupon counts one redemption unless MaxRedemptions is reached
	// (ErrState): a conditional update, safe under concurrency.
	RedeemCoupon(ctx context.Context, id string) error

	AddCredit(ctx context.Context, c *Credit) error
	UpdateCredit(ctx context.Context, c *Credit) error
	Credits(ctx context.Context, customerID string) ([]*Credit, error)

	CreateInvoice(ctx context.Context, inv *Invoice) error
	// UpdateInvoice saves inv if its stored status is still fromStatus;
	// ErrState otherwise (a concurrent payment or void won).
	UpdateInvoice(ctx context.Context, inv *Invoice, fromStatus string) error
	Invoice(ctx context.Context, id string) (*Invoice, error)
	InvoiceByRef(ctx context.Context, ref string) (*Invoice, error)
	// Invoices lists newest first: of a customer ("" = all), in a status
	// ("" = any), before the cursor (an invoice id).
	Invoices(ctx context.Context, customerID, status, before string, limit int) ([]*Invoice, error)
	// ClaimInvoice takes an open invoice whose next attempt is due for one
	// collection: it moves NextAttemptAt to until if it is still at or
	// before now. False when another round took it.
	ClaimInvoice(ctx context.Context, id string, now, until time.Time) (bool, error)
	// InvoicesToCharge are open invoices whose next attempt is due.
	InvoicesToCharge(ctx context.Context, now time.Time, limit int) ([]*Invoice, error)
	// NextInvoiceSeq is the next number of a prefix and year (1, 2, …).
	NextInvoiceSeq(ctx context.Context, prefix string, year int) (int, error)

	// NoticeLimit records the spend-limit notice of a period; false when the
	// period already had one.
	NoticeLimit(ctx context.Context, customerID string, periodStart time.Time) (bool, error)
	// SeenProviderEvent records a provider's webhook event id; false when it
	// was already processed (replay).
	SeenProviderEvent(ctx context.Context, provider, eventID string, at time.Time) (bool, error)

	// AddEvent appends to the outbox (inside the change's transaction).
	AddEvent(ctx context.Context, e *Event) error
	// ClaimEvents leases up to limit undelivered events due by now until
	// the lease ends, oldest first.
	ClaimEvents(ctx context.Context, now, lease time.Time, limit int) ([]*Event, error)
	// FinishEvent marks an event delivered, or schedules a retry (next not nil).
	FinishEvent(ctx context.Context, id string, deliveredAt time.Time, next *time.Time, lastErr string) error

	// LockOwner holds the owner's customer row until the ambient
	// transaction ends, so one owner's changes (subscribe, change plan,
	// cancel, resume, coupon, invoice now) run one at a time across
	// replicas. A missing customer is not an error.
	LockOwner(ctx context.Context, ownerID string) error

	// Lock takes or renews a named lease for owner until; false when
	// another owner holds it.
	Lock(ctx context.Context, name, owner string, now, until time.Time) (bool, error)
	Unlock(ctx context.Context, name, owner string) error
}

// Event is something that happened to a customer, for Hooks.OnEvent:
// e-mails through notify, webhooks to the customer, the app's own logic
// (provisioning on subscription.created, NF-e on invoice.finalized).
type Event struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	CustomerID string          `json:"customer_id"`
	OwnerID    string          `json:"owner_id"`
	Data       json.RawMessage `json:"data"`
	CreatedAt  time.Time       `json:"created_at"`

	Attempts    int        `json:"-"`
	NextAt      time.Time  `json:"-"`
	DeliveredAt *time.Time `json:"-"`
	LastError   string     `json:"-"`
}

// Event types.
const (
	EventInvoiceFinalized     = "invoice.finalized"
	EventInvoicePaid          = "invoice.paid"
	EventInvoicePaymentFailed = "invoice.payment_failed"
	EventInvoiceVoided        = "invoice.voided"
	EventCustomerStatus       = "customer.status_changed"
	EventSpendLimitReached    = "customer.spend_limit_reached"
	EventSubscriptionCreated  = "subscription.created"
	EventSubscriptionChanged  = "subscription.changed"
	EventSubscriptionCanceled = "subscription.canceled"
	EventTrialWillEnd         = "subscription.trial_will_end"
	EventPaymentRefunded      = "payment.refunded"
	// EventAudit records an administrator's money action (mark paid,
	// void, refund, credit, charge, coupon): data has the actor.
	EventAudit = "billing.audit"
)

// Hooks are called by the dispatcher after the commit.
type Hooks struct {
	// OnEvent receives every Event at least once (retried with backoff on
	// error): make it idempotent by Event.ID.
	OnEvent func(ctx context.Context, e Event) error
}
