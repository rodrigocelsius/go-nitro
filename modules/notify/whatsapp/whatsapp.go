// Package whatsapp delivers notify's WhatsApp channel through Meta's
// WhatsApp Cloud API. Messages a business starts must use templates
// approved in WhatsApp Manager: each notification type is mapped to one,
// and the type's whatsapp.txt renders the template's body parameters, one
// per line:
//
//	wa, _ := whatsapp.New(whatsapp.Config{AccessToken: tok, PhoneNumberID: id,
//	    Templates: map[string]whatsapp.Template{"invoice.paid": {Name: "invoice_paid"}}})
//	n, _ := notify.New(cfg, notify.WithChannel(wa), …)
//
// with templates/invoice.paid/whatsapp.txt:
//
//	{{.Recipient.Name}}
//	{{money .Data.Amount "BRL"}}
package whatsapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

// Template is an approved message template.
type Template struct {
	Name string
	// Language overrides the recipient's locale (e.g. "pt_BR").
	Language string
}

// Config of the WhatsApp Business account.
type Config struct {
	AccessToken   string `env:"WHATSAPP_ACCESS_TOKEN"`
	PhoneNumberID string `env:"WHATSAPP_PHONE_NUMBER_ID"`
	// APIVersion of the Graph API (default v21.0).
	APIVersion string `env:"WHATSAPP_API_VERSION"`
	// Templates maps notification types to approved templates.
	Templates map[string]Template
	// DefaultLanguage when the message has no locale (default en_US).
	DefaultLanguage string
	// BaseURL overrides https://graph.facebook.com (tests).
	BaseURL    string
	HTTPClient *http.Client
}

// Channel implements notify.Channel for notify.WhatsApp.
type Channel struct {
	cfg  Config
	http *http.Client
}

var (
	e164       = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
	digits     = regexp.MustCompile(`^[0-9]{1,30}$`)
	templateRE = regexp.MustCompile(`^[a-z0-9_]{1,512}$`)
	versionRE  = regexp.MustCompile(`^v[0-9]{1,3}\.[0-9]{1,3}$`)
)

// New validates cfg.
func New(cfg Config) (*Channel, error) {
	if cfg.AccessToken == "" || !digits.MatchString(cfg.PhoneNumberID) {
		return nil, errors.New("whatsapp: AccessToken and a numeric PhoneNumberID are required")
	}
	if cfg.APIVersion == "" {
		cfg.APIVersion = "v21.0"
	}
	if !versionRE.MatchString(cfg.APIVersion) {
		return nil, errors.New("whatsapp: APIVersion like v21.0")
	}
	for typ, t := range cfg.Templates {
		if !templateRE.MatchString(t.Name) {
			return nil, fmt.Errorf("whatsapp: template of %s: name of lower case letters, digits and _", typ)
		}
	}
	if cfg.DefaultLanguage == "" {
		cfg.DefaultLanguage = "en_US"
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://graph.facebook.com"
	}
	cfg.BaseURL = strings.TrimSuffix(cfg.BaseURL, "/")
	c := &Channel{cfg: cfg, http: cfg.HTTPClient}
	if c.http == nil {
		c.http = &http.Client{Timeout: 15 * time.Second}
	}
	return c, nil
}

func (*Channel) Name() notify.ChannelName { return notify.WhatsApp }

// language turns a BCP 47 locale into WhatsApp's form (pt-BR → pt_BR).
func language(locale string) string {
	base, region, ok := strings.Cut(locale, "-")
	if !ok {
		return strings.ToLower(base)
	}
	return strings.ToLower(base) + "_" + strings.ToUpper(region)
}

// retryable error codes: rate limits and temporary failures.
var retryable = map[int]bool{
	130429: true, // throughput reached
	131048: true, // spam rate limit
	131056: true, // pair rate limit
	131000: true, // something went wrong
	131016: true, // service unavailable
	2:      true, // temporary API error
	4:      true, // app rate limit
	80007:  true, // WABA rate limit
}

// Deliver sends the template message.
func (c *Channel) Deliver(ctx context.Context, m *notify.Message) error {
	t, ok := c.cfg.Templates[m.Notification.Type]
	if !ok {
		return notify.Permanent(fmt.Errorf("whatsapp: no approved template for %s", m.Notification.Type))
	}
	if !e164.MatchString(m.Recipient.Phone) {
		return notify.Permanent(errors.New("whatsapp: recipient has no E.164 phone number"))
	}
	lang := t.Language
	if lang == "" && m.Locale != "" {
		lang = language(m.Locale)
	}
	if lang == "" {
		lang = c.cfg.DefaultLanguage
	}
	var params []any
	for _, line := range strings.Split(m.Body, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			params = append(params, map[string]string{"type": "text", "text": line})
		}
	}
	tpl := map[string]any{"name": t.Name, "language": map[string]string{"code": lang}}
	if len(params) > 0 {
		tpl["components"] = []any{map[string]any{"type": "body", "parameters": params}}
	}
	body, _ := json.Marshal(map[string]any{"messaging_product": "whatsapp", "recipient_type": "individual",
		"to": strings.TrimPrefix(m.Recipient.Phone, "+"), "type": "template", "template": tpl})
	endpoint := c.cfg.BaseURL + "/" + c.cfg.APIVersion + "/" + c.cfg.PhoneNumberID + "/messages"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return notify.Permanent(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("whatsapp: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	var apiErr struct {
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &apiErr)
	err = fmt.Errorf("whatsapp: HTTP %d, code %d", resp.StatusCode, apiErr.Error.Code)
	if retryable[apiErr.Error.Code] || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return err
	}
	return notify.Permanent(err)
}
