// Package mercadopago is a billing provider for Mercado Pago over
// net/http. Each invoice is paid on a Checkout Pro page (PIX, boleto or
// card); webhooks are checked by their x-signature (HMAC of the data id, the
// request id and the timestamp) and the payment is always read back from
// the API, which is the only source of its state and amount. Notifications
// without a signature (older QR integrations) are therefore safe to accept:
// they only make the provider look the payment up.
package mercadopago

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/internal/sig"
)

// Provider is the Mercado Pago provider.
type Provider struct {
	// AccessToken of the application (MERCADOPAGO_ACCESS_TOKEN).
	AccessToken string
	// WebhookSecret is the signature secret of the webhook in the panel
	// (MERCADOPAGO_WEBHOOK_SECRET).
	WebhookSecret string
	// RequireSignature refuses notifications without x-signature.
	RequireSignature bool
	// NotificationURL is where Mercado Pago sends payment notifications
	// (https://app.example/billing/webhooks/mercadopago).
	NotificationURL string
	// ReturnURL is where the checkout sends the customer back.
	ReturnURL string
	// BaseURL of the API (default https://api.mercadopago.com).
	BaseURL string
	// HTTPClient (default: 30 s timeout).
	HTTPClient *http.Client
	// Now replaces time.Now (tests).
	Now func() time.Time
}

var _ billing.Provider = (*Provider)(nil)

// Name implements billing.Provider.
func (*Provider) Name() string { return "mercadopago" }

func (p *Provider) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// APIError is an error answer of the API (the token never appears in it).
type APIError struct {
	Status        int
	Code, Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("mercadopago: %d %s: %s", e.Status, e.Code, e.Message)
}

func (p *Provider) call(ctx context.Context, method, path, idem string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = strings.NewReader(string(b))
	}
	base := strings.TrimRight(p.BaseURL, "/")
	if base == "" {
		base = "https://api.mercadopago.com"
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	if idem != "" {
		req.Header.Set("X-Idempotency-Key", idem)
	}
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
		return fmt.Errorf("mercadopago: %s %s: %w", method, strings.SplitN(path, "?", 2)[0], err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var e struct{ Error, Message string }
		_ = json.Unmarshal(raw, &e)
		return &APIError{Status: res.StatusCode, Code: e.Error, Message: e.Message}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

type payment struct {
	ID                json.Number `json:"id"`
	Status            string      `json:"status"`
	StatusDetail      string      `json:"status_detail"`
	TransactionAmount json.Number `json:"transaction_amount"`
	CurrencyID        string      `json:"currency_id"`
	ExternalReference string      `json:"external_reference"`
}

func reference(inv billing.Invoice) string { return inv.ID + ":" + strconv.Itoa(inv.Attempts) }

func invoiceOf(ref string) string {
	id, _, _ := strings.Cut(ref, ":")
	return id
}

// EnsureCustomer implements billing.Provider: Checkout Pro needs no
// customer; our id stands for it.
func (*Provider) EnsureCustomer(_ context.Context, c billing.Customer) (string, error) {
	return "mp_" + c.ID, nil
}

// SetupURL implements billing.Provider: nothing to set up.
func (*Provider) SetupURL(_ context.Context, _ billing.Customer, successURL, _ string) (string, error) {
	return successURL, nil
}

// approved looks for a payment of the attempt ("" when none is approved
// or in progress).
func (p *Provider) find(ctx context.Context, ref string) (*payment, error) {
	var out struct {
		Results []payment `json:"results"`
	}
	q := url.Values{"external_reference": {ref}, "sort": {"date_created"}, "criteria": {"desc"}}
	if err := p.call(ctx, http.MethodGet, "/v1/payments/search?"+q.Encode(), "", nil, &out); err != nil {
		return nil, err
	}
	var pending *payment
	for i := range out.Results {
		switch out.Results[i].Status {
		case "approved":
			return &out.Results[i], nil
		case "pending", "in_process", "authorized":
			if pending == nil {
				pending = &out.Results[i]
			}
		}
	}
	return pending, nil
}

// Charge implements billing.Provider: a payment of the attempt already
// approved settles it; otherwise the customer pays on a Checkout Pro page,
// until the due date (then the attempt fails and dunning goes on).
func (p *Provider) Charge(ctx context.Context, c billing.Customer, inv billing.Invoice) (billing.ChargeResult, error) {
	ref := reference(inv)
	pm, err := p.find(ctx, ref)
	if err != nil {
		return billing.ChargeResult{}, err
	}
	if pm != nil && pm.Status == "approved" {
		return billing.ChargeResult{Status: billing.ChargePaid, Ref: pm.ID.String()}, nil
	}
	if pm == nil && !inv.DueAt.IsZero() && p.now().After(inv.DueAt) {
		return billing.ChargeResult{Status: billing.ChargeFailed, Error: "not paid by the due date"}, nil
	}
	u, err := p.checkout(ctx, c, inv, ref)
	if err != nil {
		return billing.ChargeResult{}, err
	}
	r := billing.ChargeResult{Status: billing.ChargePending, URL: u}
	if pm != nil {
		r.Ref = pm.ID.String()
	}
	return r, nil
}

func (p *Provider) checkout(ctx context.Context, c billing.Customer, inv billing.Invoice, ref string) (string, error) {
	in := map[string]any{
		"items": []map[string]any{{"id": inv.ID, "title": "Invoice " + inv.Number, "quantity": 1, "currency_id": string(inv.Currency),
			"unit_price": json.Number(sig.Decimal(inv.Total))}},
		"external_reference": ref,
		"payer":              map[string]string{"email": c.Email, "name": c.Name},
	}
	if p.NotificationURL != "" {
		in["notification_url"] = p.NotificationURL
	}
	if p.ReturnURL != "" {
		in["back_urls"] = map[string]string{"success": p.ReturnURL, "pending": p.ReturnURL, "failure": p.ReturnURL}
		in["auto_return"] = "approved"
	}
	if !inv.DueAt.IsZero() {
		in["expires"] = true
		in["expiration_date_to"] = inv.DueAt.UTC().Format("2006-01-02T15:04:05.000-07:00")
	}
	var out struct {
		InitPoint string `json:"init_point"`
	}
	if err := p.call(ctx, http.MethodPost, "/checkout/preferences", "pref-"+ref, in, &out); err != nil {
		return "", err
	}
	return out.InitPoint, nil
}

// PaymentURL implements billing.Provider.
func (p *Provider) PaymentURL(ctx context.Context, c billing.Customer, inv billing.Invoice) (string, error) {
	if inv.PaymentURL != "" {
		return inv.PaymentURL, nil
	}
	return p.checkout(ctx, c, inv, reference(inv))
}

// Refund implements billing.Provider.
func (p *Provider) Refund(ctx context.Context, _ billing.Customer, inv billing.Invoice, amount int64) error {
	if inv.ProviderRef == "" {
		return errors.New("mercadopago: the invoice has no payment")
	}
	return p.call(ctx, http.MethodPost, "/v1/payments/"+url.PathEscape(inv.ProviderRef)+"/refunds",
		fmt.Sprintf("refund-%s-%d-%d", inv.ID, inv.Refunded, amount), map[string]any{"amount": json.Number(sig.Decimal(amount))}, nil)
}

var dataIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Verify checks an x-signature header ("ts=…,v1=…") against the
// manifest "id:<data.id>;request-id:<x-request-id>;ts:<ts>;".
func Verify(secret, signature, requestID, dataID string) bool {
	if secret == "" || len(signature) > 1024 {
		return false
	}
	var ts, v1 string
	for _, part := range strings.Split(signature, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "ts":
			ts = v
		case "v1":
			v1 = v
		}
	}
	if ts == "" || v1 == "" {
		return false
	}
	want := Sign(secret, ts, requestID, dataID)
	return hmac.Equal([]byte(v1), []byte(want))
}

// Sign is the v1 of a manifest (tests and tools).
func Sign(secret, ts, requestID, dataID string) string {
	var m strings.Builder
	if dataID != "" {
		m.WriteString("id:" + strings.ToLower(dataID) + ";")
	}
	if requestID != "" {
		m.WriteString("request-id:" + requestID + ";")
	}
	m.WriteString("ts:" + ts + ";")
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(m.String()))
	return hex.EncodeToString(h.Sum(nil))
}

// Webhook implements billing.Provider.
func (p *Provider) Webhook(ctx context.Context, r billing.WebhookRequest) (billing.WebhookEvent, error) {
	var body struct {
		Type string `json:"type"`
		Data struct {
			ID json.Number `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &body)
	typ, id := r.Query.Get("type"), r.Query.Get("data.id")
	if typ == "" {
		typ = r.Query.Get("topic")
	}
	if typ == "" {
		typ = body.Type
	}
	if id == "" {
		id = r.Query.Get("id")
	}
	if id == "" {
		id = body.Data.ID.String()
	}
	if s := r.Header.Get("x-signature"); s != "" || p.RequireSignature {
		if !Verify(p.WebhookSecret, s, r.Header.Get("x-request-id"), r.Query.Get("data.id")) {
			return billing.WebhookEvent{}, billing.ErrBadSignature
		}
	}
	if typ != "payment" {
		return billing.WebhookEvent{Kind: billing.WebhookIgnore}, nil
	}
	if !dataIDRE.MatchString(id) {
		return billing.WebhookEvent{}, domain.Invalid("malformed Mercado Pago notification")
	}
	var pm payment
	if err := p.call(ctx, http.MethodGet, "/v1/payments/"+url.PathEscape(id), "", nil, &pm); err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return billing.WebhookEvent{Kind: billing.WebhookIgnore}, nil
		}
		return billing.WebhookEvent{}, err // 500: Mercado Pago retries
	}
	out := billing.WebhookEvent{ID: "payment:" + pm.ID.String() + ":" + pm.Status, Kind: billing.WebhookIgnore,
		Ref: pm.ID.String(), InvoiceID: invoiceOf(pm.ExternalReference)}
	if pm.Status == "approved" {
		cur, err := domain.ParseCurrency(pm.CurrencyID)
		if err != nil || cur.Exponent() != 2 {
			return billing.WebhookEvent{}, domain.Invalid("unsupported Mercado Pago currency")
		}
		amount, err := sig.ParseDecimal(pm.TransactionAmount.String())
		if err != nil || amount <= 0 {
			return billing.WebhookEvent{}, domain.Invalid("malformed Mercado Pago amount")
		}
		out.Kind, out.Amount, out.Currency = billing.WebhookPaid, amount, cur
	}
	return out, nil
}
