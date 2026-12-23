// Package stripe is a billing provider for Stripe over net/http (no SDK).
// Customers save a card on a Checkout page (mode=setup); invoices are
// charged off-session with a PaymentIntent whose idempotency key is the
// invoice and attempt; webhooks are verified with the endpoint's signing
// secret. Card data never reaches the app.
package stripe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/internal/sig"
)

// APIVersion is sent as Stripe-Version.
const APIVersion = "2024-06-20"

// Provider is the Stripe provider.
type Provider struct {
	// Key is the secret API key (STRIPE_SECRET_KEY; a test key in test mode).
	Key string
	// WebhookSecret is the endpoint's signing secret (STRIPE_WEBHOOK_SECRET).
	WebhookSecret string
	// BaseURL of the API (default https://api.stripe.com; stripe-mock in
	// tests).
	BaseURL string
	// Tolerance of the webhook timestamp (default 5 minutes).
	Tolerance time.Duration
	// HTTPClient (default: 30 s timeout).
	HTTPClient *http.Client
	// Now replaces time.Now (tests).
	Now func() time.Time
}

var _ billing.Provider = (*Provider)(nil)

// Name implements billing.Provider.
func (*Provider) Name() string { return "stripe" }

func (p *Provider) base() string {
	if p.BaseURL == "" {
		return "https://api.stripe.com"
	}
	return strings.TrimRight(p.BaseURL, "/")
}

func (p *Provider) client() *http.Client {
	if p.HTTPClient == nil {
		return &http.Client{Timeout: 30 * time.Second}
	}
	return p.HTTPClient
}

func (p *Provider) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// APIError is an error answer of the API. The key never appears in it.
type APIError struct {
	Status                  int
	Type, Code, Message     string
	PaymentIntent, PIStatus string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("stripe: %d %s %s: %s", e.Status, e.Type, e.Code, e.Message)
}

// declined reports a payment failure (not an outage).
func (e *APIError) declined() bool {
	return e.Type == "card_error" || e.Status == http.StatusPaymentRequired
}

func (p *Provider) call(ctx context.Context, method, path string, form url.Values, idem string, out any) error {
	var body io.Reader
	u := p.base() + path
	if method == http.MethodGet {
		if len(form) > 0 {
			u += "?" + form.Encode()
		}
	} else {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(p.Key, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Stripe-Version", APIVersion)
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	res, err := p.client().Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is ours, but keep errors short
		}
		return fmt.Errorf("stripe: %s %s: %w", method, path, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var se struct {
			Error struct {
				Type, Code, Message string
				DeclineCode         string `json:"decline_code"`
				PaymentIntent       *struct {
					ID, Status string
				} `json:"payment_intent"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &se)
		e := &APIError{Status: res.StatusCode, Type: se.Error.Type, Code: se.Error.Code, Message: se.Error.Message}
		if se.Error.DeclineCode != "" {
			e.Code = se.Error.DeclineCode
		}
		if pi := se.Error.PaymentIntent; pi != nil {
			e.PaymentIntent, e.PIStatus = pi.ID, pi.Status
		}
		return e
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// EnsureCustomer implements billing.Provider.
func (p *Provider) EnsureCustomer(ctx context.Context, c billing.Customer) (string, error) {
	if c.ProviderID != "" && c.Provider == p.Name() {
		return c.ProviderID, nil
	}
	form := url.Values{"metadata[customer_id]": {c.ID}, "metadata[owner_id]": {c.OwnerID}}
	if c.Name != "" {
		form.Set("name", c.Name)
	}
	if c.Email != "" {
		form.Set("email", c.Email)
	}
	var out struct{ ID string }
	if err := p.call(ctx, http.MethodPost, "/v1/customers", form, "customer-"+c.ID, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// SetupURL implements billing.Provider: a Checkout session in setup mode.
func (p *Provider) SetupURL(ctx context.Context, c billing.Customer, successURL, cancelURL string) (string, error) {
	if cancelURL == "" {
		cancelURL = successURL
	}
	form := url.Values{"mode": {"setup"}, "customer": {c.ProviderID}, "currency": {strings.ToLower(string(c.Currency))},
		"success_url": {successURL}, "cancel_url": {cancelURL}, "setup_intent_data[metadata][customer_id]": {c.ID}}
	var out struct{ URL string }
	if err := p.call(ctx, http.MethodPost, "/v1/checkout/sessions", form, "", &out); err != nil {
		return "", err
	}
	return out.URL, nil
}

// PortalURL is the Customer Portal, where the customer manages cards and
// sees payments; it comes back to returnURL.
func (p *Provider) PortalURL(ctx context.Context, c billing.Customer, returnURL string) (string, error) {
	var out struct{ URL string }
	err := p.call(ctx, http.MethodPost, "/v1/billing_portal/sessions", url.Values{"customer": {c.ProviderID}, "return_url": {returnURL}}, "", &out)
	return out.URL, err
}

type paymentIntent struct {
	ID               string
	Status           string
	Amount           int64
	AmountReceived   int64 `json:"amount_received"`
	Currency         string
	Metadata         map[string]string
	LastPaymentError *struct {
		Code        string
		DeclineCode string `json:"decline_code"`
		Message     string
	} `json:"last_payment_error"`
}

func (pi paymentIntent) result() billing.ChargeResult {
	switch pi.Status {
	case "succeeded":
		return billing.ChargeResult{Status: billing.ChargePaid, Ref: pi.ID}
	case "processing", "requires_action", "requires_confirmation":
		return billing.ChargeResult{Status: billing.ChargePending, Ref: pi.ID}
	}
	msg := "payment failed"
	if e := pi.LastPaymentError; e != nil && (e.DeclineCode != "" || e.Code != "") {
		msg = strings.ReplaceAll(firstNonEmpty(e.DeclineCode, e.Code), "_", " ")
	}
	return billing.ChargeResult{Status: billing.ChargeFailed, Ref: pi.ID, Error: msg}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Charge implements billing.Provider. A payment still in flight from an
// earlier call (inv.ProviderRef) is checked instead of creating another;
// a new PaymentIntent's idempotency key is the invoice and attempt.
func (p *Provider) Charge(ctx context.Context, c billing.Customer, inv billing.Invoice) (billing.ChargeResult, error) {
	if strings.HasPrefix(inv.ProviderRef, "pi_") {
		var pi paymentIntent
		if err := p.call(ctx, http.MethodGet, "/v1/payment_intents/"+url.PathEscape(inv.ProviderRef), nil, "", &pi); err != nil {
			return billing.ChargeResult{}, err
		}
		if pi.Metadata["invoice_id"] == inv.ID && pi.Status != "requires_payment_method" && pi.Status != "canceled" {
			return pi.result(), nil
		}
	}
	if c.ProviderID == "" {
		return billing.ChargeResult{Status: billing.ChargeFailed, Error: "no payment method"}, nil
	}
	var methods struct {
		Data []struct{ ID string }
	}
	if err := p.call(ctx, http.MethodGet, "/v1/customers/"+url.PathEscape(c.ProviderID)+"/payment_methods",
		url.Values{"limit": {"1"}}, "", &methods); err != nil {
		return billing.ChargeResult{}, err
	}
	if len(methods.Data) == 0 {
		return billing.ChargeResult{Status: billing.ChargeFailed, Error: "no payment method"}, nil
	}
	form := url.Values{"payment_method": {methods.Data[0].ID}, "amount": {strconv.FormatInt(inv.Total, 10)},
		"currency": {strings.ToLower(string(inv.Currency))}, "customer": {c.ProviderID}, "confirm": {"true"},
		"off_session": {"true"}, "description": {"Invoice " + inv.Number}, "metadata[invoice_id]": {inv.ID},
		"metadata[customer_id]": {c.ID}}
	var pi paymentIntent
	err := p.call(ctx, http.MethodPost, "/v1/payment_intents", form, fmt.Sprintf("invoice-%s-%d", inv.ID, inv.Attempts), &pi)
	var ae *APIError
	if errors.As(err, &ae) && ae.declined() {
		return billing.ChargeResult{Status: billing.ChargeFailed, Ref: ae.PaymentIntent, Error: strings.ReplaceAll(firstNonEmpty(ae.Code, "card declined"), "_", " ")}, nil
	}
	if err != nil {
		return billing.ChargeResult{}, err
	}
	return pi.result(), nil
}

// PaymentURL implements billing.Provider: Stripe charges saved cards, so
// the customer goes to the portal to fix the card ("" without one).
func (p *Provider) PaymentURL(ctx context.Context, c billing.Customer, _ billing.Invoice) (string, error) {
	if c.ProviderID == "" {
		return "", nil
	}
	return p.PortalURL(ctx, c, "")
}

// Refund implements billing.Provider; the key makes a retried refund of
// the same amount after the same refunds idempotent.
func (p *Provider) Refund(ctx context.Context, _ billing.Customer, inv billing.Invoice, amount int64) error {
	if !strings.HasPrefix(inv.ProviderRef, "pi_") {
		return errors.New("stripe: the invoice has no PaymentIntent")
	}
	form := url.Values{"payment_intent": {inv.ProviderRef}, "amount": {strconv.FormatInt(amount, 10)},
		"metadata[invoice_id]": {inv.ID}}
	return p.call(ctx, http.MethodPost, "/v1/refunds", form, fmt.Sprintf("refund-%s-%d-%d", inv.ID, inv.Refunded, amount), nil)
}

// Sign builds a Stripe-Signature for body now (tests and tools).
func (p *Provider) Sign(body []byte) string { return sig.Sign(body, p.WebhookSecret, p.now()) }

// Webhook implements billing.Provider: it verifies Stripe-Signature and
// reads payment_intent.succeeded and payment_intent.payment_failed.
func (p *Provider) Webhook(_ context.Context, r billing.WebhookRequest) (billing.WebhookEvent, error) {
	if !sig.Verify(r.Body, r.Header.Get("Stripe-Signature"), p.WebhookSecret, p.now(), p.Tolerance) {
		return billing.WebhookEvent{}, billing.ErrBadSignature
	}
	var ev struct {
		ID   string
		Type string
		Data struct {
			Object paymentIntent
		}
	}
	if err := json.Unmarshal(r.Body, &ev); err != nil || ev.ID == "" {
		return billing.WebhookEvent{}, domain.Invalid("malformed Stripe event")
	}
	pi := ev.Data.Object
	out := billing.WebhookEvent{ID: ev.ID, Kind: billing.WebhookIgnore, Ref: pi.ID, InvoiceID: pi.Metadata["invoice_id"]}
	switch ev.Type {
	case "payment_intent.succeeded":
		cur, err := domain.ParseCurrency(strings.ToUpper(pi.Currency))
		if err != nil || pi.AmountReceived <= 0 || pi.ID == "" {
			return billing.WebhookEvent{}, domain.Invalid("malformed Stripe event")
		}
		out.Kind, out.Amount, out.Currency = billing.WebhookPaid, pi.AmountReceived, cur
	case "payment_intent.payment_failed":
		out.Kind, out.Error = billing.WebhookFailed, pi.result().Error
	}
	return out, nil
}
