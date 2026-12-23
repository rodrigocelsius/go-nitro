// Package manual is a billing provider that collects nothing by itself:
// invoices stay open until an operator marks them paid (Billing.MarkPaid)
// or a signed webhook says so. For transfers, PIX to the company's key,
// development and tests.
package manual

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/internal/sig"
)

// Header carries the webhook signature: "t=<unix>,v1=<hex HMAC-SHA256 of
// "<t>.<body>">".
const Header = "X-Billing-Signature"

// Provider is the manual provider.
type Provider struct {
	// Secret signs webhooks (BILLING_MANUAL_SECRET); without it webhooks are
	// refused.
	Secret string
	// PayURL is a page of the app where customers see how to pay an invoice
	// (its id is appended: PayURL + "/" + id).
	PayURL string
	// Development: a customer whose name or e-mail has "+pay" pays every
	// charge at once and one with "+fail" fails it (dunning end to end).
	Development bool
	// Tolerance of the signature's timestamp (default 5 minutes).
	Tolerance time.Duration
	// Now replaces time.Now (tests).
	Now func() time.Time
}

var _ billing.Provider = (*Provider)(nil)

// Name implements billing.Provider.
func (*Provider) Name() string { return "manual" }

// EnsureCustomer implements billing.Provider.
func (*Provider) EnsureCustomer(_ context.Context, c billing.Customer) (string, error) {
	return "manual_" + c.ID, nil
}

// SetupURL implements billing.Provider: nothing to set up, back to the app.
func (*Provider) SetupURL(_ context.Context, _ billing.Customer, successURL, _ string) (string, error) {
	return successURL, nil
}

// Charge implements billing.Provider: the invoice waits for a payment.
func (p *Provider) Charge(_ context.Context, c billing.Customer, inv billing.Invoice) (billing.ChargeResult, error) {
	ref := "manual_" + inv.ID + "_" + strconv.Itoa(inv.Attempts)
	if p.Development {
		tag := strings.ToLower(c.Name + " " + c.Email)
		switch {
		case strings.Contains(tag, "+fail"):
			return billing.ChargeResult{Status: billing.ChargeFailed, Ref: ref, Error: "card declined (+fail)"}, nil
		case strings.Contains(tag, "+pay"):
			return billing.ChargeResult{Status: billing.ChargePaid, Ref: ref}, nil
		}
	}
	return billing.ChargeResult{Status: billing.ChargePending, URL: p.url(inv.ID)}, nil
}

func (p *Provider) url(id string) string {
	if p.PayURL == "" {
		return ""
	}
	return strings.TrimRight(p.PayURL, "/") + "/" + id
}

// PaymentURL implements billing.Provider.
func (p *Provider) PaymentURL(_ context.Context, _ billing.Customer, inv billing.Invoice) (string, error) {
	return p.url(inv.ID), nil
}

// Refund implements billing.Provider: the operator returns the money; the
// invoice records it.
func (*Provider) Refund(context.Context, billing.Customer, billing.Invoice, int64) error { return nil }

// Webhook is the body of a manual webhook, sent by the app's own systems
// (a bank reconciliation, an ERP).
type Webhook struct {
	// ID is unique per notification (replays are ignored).
	ID        string `json:"id"`
	InvoiceID string `json:"invoice_id"`
	Paid      bool   `json:"paid"`
	// Amount and Currency received: must match the invoice.
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
	Reference string `json:"reference"`
	Error     string `json:"error"`
}

// Sign returns the X-Billing-Signature of body now.
func (p *Provider) Sign(body []byte) string { return sig.Sign(body, p.Secret, p.now()) }

func (p *Provider) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Webhook implements billing.Provider.
func (p *Provider) Webhook(_ context.Context, r billing.WebhookRequest) (billing.WebhookEvent, error) {
	if !sig.Verify(r.Body, r.Header.Get(Header), p.Secret, p.now(), p.Tolerance) {
		return billing.WebhookEvent{}, billing.ErrBadSignature
	}
	var w Webhook
	if err := json.Unmarshal(r.Body, &w); err != nil || w.ID == "" || w.InvoiceID == "" || len(w.ID) > 200 {
		return billing.WebhookEvent{}, domain.Invalid("the body is {id, invoice_id, paid, amount, currency, reference, error}")
	}
	ev := billing.WebhookEvent{ID: w.ID, Kind: billing.WebhookFailed, InvoiceID: w.InvoiceID, Ref: w.Reference, Error: w.Error}
	if w.Paid {
		cur, err := domain.ParseCurrency(w.Currency)
		if err != nil || w.Amount <= 0 {
			return billing.WebhookEvent{}, domain.Invalid("a payment carries its amount and currency")
		}
		ev.Kind, ev.Amount, ev.Currency, ev.Error = billing.WebhookPaid, w.Amount, cur, ""
	}
	return ev, nil
}
