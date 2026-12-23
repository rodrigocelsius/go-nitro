// Package asaas is a billing provider for Asaas (PIX, boleto and card) over
// net/http. Each invoice attempt becomes an Asaas payment that the customer
// pays on Asaas's page (or by PIX QR code); once a customer has paid by
// card, later invoices are charged to that card's token at once. Webhooks
// are authenticated by the asaas-access-token chosen when the webhook was
// created, compared in constant time, and the payment is always read back
// from the API before anything changes. Asaas bills in BRL only.
package asaas

import (
	"context"
	"crypto/subtle"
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

// Base URLs of the API.
const (
	Production = "https://api.asaas.com/v3"
	Sandbox    = "https://api-sandbox.asaas.com/v3"
)

// Provider is the Asaas provider.
type Provider struct {
	// APIKey is the account's key (ASAAS_API_KEY), sent as access_token.
	APIKey string
	// WebhookToken is the authentication token set on the webhook in Asaas's
	// panel (ASAAS_WEBHOOK_TOKEN); without it webhooks are refused.
	WebhookToken string
	// BaseURL of the API (default Production; Sandbox for tests).
	BaseURL string
	// UserAgent is required by Asaas for new accounts (default
	// "go-nitro-billing").
	UserAgent string
	// HTTPClient (default: 30 s timeout).
	HTTPClient *http.Client
	// Now replaces time.Now (tests).
	Now func() time.Time
}

var _ billing.Provider = (*Provider)(nil)

// Name implements billing.Provider.
func (*Provider) Name() string { return "asaas" }

func (p *Provider) base() string {
	if p.BaseURL == "" {
		return Production
	}
	return strings.TrimRight(p.BaseURL, "/")
}

func (p *Provider) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// APIError is an error answer of the API (the key never appears in it).
type APIError struct {
	Status int
	Code   string
	Detail string
}

func (e *APIError) Error() string { return fmt.Sprintf("asaas: %d %s: %s", e.Status, e.Code, e.Detail) }

func (p *Provider) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base()+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("access_token", p.APIKey)
	req.Header.Set("Content-Type", "application/json")
	ua := p.UserAgent
	if ua == "" {
		ua = "go-nitro-billing"
	}
	req.Header.Set("User-Agent", ua)
	hc := p.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("asaas: %s %s: %w", method, strings.SplitN(path, "?", 2)[0], err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var e struct {
			Errors []struct{ Code, Description string }
		}
		_ = json.Unmarshal(raw, &e)
		ae := &APIError{Status: res.StatusCode}
		if len(e.Errors) > 0 {
			ae.Code, ae.Detail = e.Errors[0].Code, e.Errors[0].Description
		}
		return ae
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// payment is an Asaas payment ("cobrança").
type payment struct {
	ID                string      `json:"id"`
	Status            string      `json:"status"`
	Value             json.Number `json:"value"`
	BillingType       string      `json:"billingType"`
	InvoiceURL        string      `json:"invoiceUrl"`
	ExternalReference string      `json:"externalReference"`
	CreditCard        *struct {
		Token string `json:"creditCardToken"`
	} `json:"creditCard"`
}

func (pm *payment) result() billing.ChargeResult {
	switch pm.Status {
	case "RECEIVED", "CONFIRMED", "RECEIVED_IN_CASH":
		return billing.ChargeResult{Status: billing.ChargePaid, Ref: pm.ID}
	case "PENDING", "AWAITING_RISK_ANALYSIS", "AUTHORIZED":
		return billing.ChargeResult{Status: billing.ChargePending, Ref: pm.ID, URL: pm.InvoiceURL}
	case "OVERDUE":
		return billing.ChargeResult{Status: billing.ChargeFailed, Ref: pm.ID, Error: "the payment is overdue"}
	}
	return billing.ChargeResult{Status: billing.ChargeFailed, Ref: pm.ID, Error: "payment " + strings.ToLower(pm.Status)}
}

// reference ties an Asaas payment to an invoice attempt: "<invoice>:<attempt>".
func reference(inv billing.Invoice) string { return inv.ID + ":" + strconv.Itoa(inv.Attempts) }

func invoiceOf(ref string) string {
	id, _, _ := strings.Cut(ref, ":")
	return id
}

// EnsureCustomer implements billing.Provider (externalReference = our id).
func (p *Provider) EnsureCustomer(ctx context.Context, c billing.Customer) (string, error) {
	if c.ProviderID != "" && c.Provider == p.Name() {
		return c.ProviderID, nil
	}
	var list struct {
		Data []struct{ ID string } `json:"data"`
	}
	if err := p.call(ctx, http.MethodGet, "/customers?externalReference="+url.QueryEscape(c.ID), nil, &list); err != nil {
		return "", err
	}
	if len(list.Data) > 0 {
		return list.Data[0].ID, nil
	}
	in := map[string]string{"name": c.Name, "email": c.Email, "cpfCnpj": c.TaxID, "externalReference": c.ID}
	if in["name"] == "" {
		in["name"] = c.ID
	}
	var out struct{ ID string }
	if err := p.call(ctx, http.MethodPost, "/customers", in, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// SetupURL implements billing.Provider: nothing to set up (the first card
// payment saves the card); back to the app.
func (*Provider) SetupURL(_ context.Context, _ billing.Customer, successURL, _ string) (string, error) {
	return successURL, nil
}

// savedCard is the token of the customer's last card payment ("" if none).
func (p *Provider) savedCard(ctx context.Context, customer string) (string, error) {
	var list struct {
		Data []payment `json:"data"`
	}
	q := url.Values{"customer": {customer}, "billingType": {"CREDIT_CARD"}, "status": {"CONFIRMED"}, "limit": {"1"}}
	if err := p.call(ctx, http.MethodGet, "/payments?"+q.Encode(), nil, &list); err != nil {
		return "", err
	}
	for _, pm := range list.Data {
		if pm.CreditCard != nil && pm.CreditCard.Token != "" {
			return pm.CreditCard.Token, nil
		}
	}
	return "", nil
}

// Charge implements billing.Provider. An attempt has one Asaas payment
// (found by its reference before creating another); with a saved card it is
// charged at once, otherwise it waits for the customer on Asaas's page.
func (p *Provider) Charge(ctx context.Context, c billing.Customer, inv billing.Invoice) (billing.ChargeResult, error) {
	if inv.Currency != "BRL" {
		return billing.ChargeResult{Status: billing.ChargeFailed, Error: "Asaas only bills in BRL"}, nil
	}
	ref := reference(inv)
	var list struct {
		Data []payment `json:"data"`
	}
	if err := p.call(ctx, http.MethodGet, "/payments?externalReference="+url.QueryEscape(ref), nil, &list); err != nil {
		return billing.ChargeResult{}, err
	}
	for _, pm := range list.Data {
		if pm.Status != "REFUNDED" && pm.Status != "DELETED" {
			return pm.result(), nil
		}
	}
	due := inv.DueAt
	if today := p.now(); due.Before(today) {
		due = today
	}
	in := map[string]any{"customer": c.ProviderID, "billingType": "UNDEFINED", "value": json.Number(sig.Decimal(inv.Total)),
		"dueDate": due.Format("2006-01-02"), "description": "Invoice " + inv.Number, "externalReference": ref}
	token, err := p.savedCard(ctx, c.ProviderID)
	if err != nil {
		return billing.ChargeResult{}, err
	}
	if token != "" {
		in["billingType"], in["creditCardToken"] = "CREDIT_CARD", token
	}
	var pm payment
	err = p.call(ctx, http.MethodPost, "/payments", in, &pm)
	var ae *APIError
	if token != "" && errors.As(err, &ae) && ae.Status == http.StatusBadRequest {
		return billing.ChargeResult{Status: billing.ChargeFailed, Error: "card declined"}, nil
	}
	if err != nil {
		return billing.ChargeResult{}, err
	}
	return pm.result(), nil
}

// PaymentURL implements billing.Provider: the invoice's Asaas page (PIX,
// boleto or card).
func (p *Provider) PaymentURL(ctx context.Context, c billing.Customer, inv billing.Invoice) (string, error) {
	if inv.PaymentURL != "" {
		return inv.PaymentURL, nil
	}
	r, err := p.Charge(ctx, c, inv)
	return r.URL, err
}

// PixQRCode returns the PIX QR code (a base64 PNG) and its copy-and-paste
// payload for an Asaas payment (an invoice's ProviderRef).
func (p *Provider) PixQRCode(ctx context.Context, paymentID string) (image, payload string, err error) {
	var out struct {
		EncodedImage string `json:"encodedImage"`
		Payload      string `json:"payload"`
	}
	err = p.call(ctx, http.MethodGet, "/payments/"+url.PathEscape(paymentID)+"/pixQrCode", nil, &out)
	return out.EncodedImage, out.Payload, err
}

// Refund implements billing.Provider.
func (p *Provider) Refund(ctx context.Context, _ billing.Customer, inv billing.Invoice, amount int64) error {
	if inv.ProviderRef == "" {
		return errors.New("asaas: the invoice has no payment")
	}
	return p.call(ctx, http.MethodPost, "/payments/"+url.PathEscape(inv.ProviderRef)+"/refund",
		map[string]any{"value": json.Number(sig.Decimal(amount)), "description": "Refund of " + inv.Number}, nil)
}

// Webhook implements billing.Provider. The token proves the call came from
// the account's webhook; the payment's state, amount and reference are then
// read from the API, never from the body.
func (p *Provider) Webhook(ctx context.Context, r billing.WebhookRequest) (billing.WebhookEvent, error) {
	got := r.Header.Get("asaas-access-token")
	if p.WebhookToken == "" || subtle.ConstantTimeCompare([]byte(got), []byte(p.WebhookToken)) != 1 {
		return billing.WebhookEvent{}, billing.ErrBadSignature
	}
	var ev struct {
		ID      string `json:"id"`
		Event   string `json:"event"`
		Payment *struct {
			ID string `json:"id"`
		} `json:"payment"`
	}
	if err := json.Unmarshal(r.Body, &ev); err != nil {
		return billing.WebhookEvent{}, domain.Invalid("malformed Asaas event")
	}
	if ev.Payment == nil || ev.Payment.ID == "" || !strings.HasPrefix(ev.Event, "PAYMENT_") {
		return billing.WebhookEvent{Kind: billing.WebhookIgnore}, nil
	}
	var pm payment
	if err := p.call(ctx, http.MethodGet, "/payments/"+url.PathEscape(ev.Payment.ID), nil, &pm); err != nil {
		return billing.WebhookEvent{}, err // 500: Asaas retries
	}
	out := billing.WebhookEvent{ID: ev.ID, Kind: billing.WebhookIgnore, Ref: pm.ID, InvoiceID: invoiceOf(pm.ExternalReference)}
	if out.ID == "" {
		out.ID = ev.Event + ":" + pm.ID
	}
	switch res := pm.result(); {
	case res.Status == billing.ChargePaid:
		amount, err := sig.ParseDecimal(pm.Value.String())
		if err != nil || amount <= 0 {
			return billing.WebhookEvent{}, domain.Invalid("malformed Asaas payment value")
		}
		out.Kind, out.Amount, out.Currency = billing.WebhookPaid, amount, "BRL"
	case pm.Status == "OVERDUE": // other states (refunded, deleted) change nothing here
		out.Kind, out.Error = billing.WebhookFailed, res.Error
	}
	return out, nil
}
