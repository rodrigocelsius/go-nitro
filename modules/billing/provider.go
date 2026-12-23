package billing

import (
	"context"
	"net/http"
	"net/url"
)

// Provider collects payments. Implementations only use net/http (no SDKs):
// billing/manual, billing/stripe, billing/asaas, billing/mercadopago.
// Card data never passes through the app: customers enter it on the
// provider's pages (out of PCI scope).
type Provider interface {
	Name() string
	// EnsureCustomer returns the provider's id of c, creating it if needed.
	EnsureCustomer(ctx context.Context, c Customer) (string, error)
	// SetupURL is a provider page where the customer saves a payment method
	// ("" with ErrNoPaymentMethod when the provider has none).
	SetupURL(ctx context.Context, c Customer, successURL, cancelURL string) (string, error)
	// Charge tries to collect inv. It must be idempotent per invoice and
	// attempt (inv.ID, inv.Attempts): a retried call never charges twice.
	Charge(ctx context.Context, c Customer, inv Invoice) (ChargeResult, error)
	// PaymentURL is a page where the customer pays inv now (PIX, boleto,
	// checkout).
	PaymentURL(ctx context.Context, c Customer, inv Invoice) (string, error)
	// Webhook verifies a notification and reads it. A provider whose
	// verification is weak confirms the state through its API before
	// answering. ErrBadSignature for anything not authentic.
	Webhook(ctx context.Context, r WebhookRequest) (WebhookEvent, error)
	// Refund returns amount (minor units) of a paid invoice.
	Refund(ctx context.Context, c Customer, inv Invoice, amount int64) error
}

// Charge outcomes.
const (
	ChargePaid    = "paid"
	ChargePending = "pending" // waiting for the customer (PIX, boleto) or the provider
	ChargeFailed  = "failed"
)

// ChargeResult is the outcome of a payment attempt.
type ChargeResult struct {
	Status string
	// Ref is the provider's payment id; URL a page where the customer pays.
	Ref, URL string
	// Error is a reason safe to show the customer ("card declined").
	Error string
}

// WebhookRequest is a provider's HTTP notification, unparsed.
type WebhookRequest struct {
	Header http.Header
	Query  url.Values
	Body   []byte
}

// Webhook kinds.
const (
	WebhookPaid   = "paid"
	WebhookFailed = "failed"
	WebhookIgnore = "ignore"
)

// WebhookEvent is a verified provider notification about a payment.
type WebhookEvent struct {
	// ID is the provider's event id: processed once.
	ID   string
	Kind string
	// Ref is the provider's payment id; InvoiceID ours when the provider
	// carries it back.
	Ref, InvoiceID string
	// Amount and Currency paid (minor units). A paid event must carry the
	// amount: it is checked against the invoice's total.
	Amount   int64
	Currency Currency
	Error    string
}
