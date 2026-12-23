// Package twilio delivers notify's SMS channel through Twilio's
// Programmable Messaging API:
//
//	sms, _ := twilio.New(twilio.Config{AccountSID: sid, AuthToken: tok, From: "+15005550006"})
//	n, _ := notify.New(cfg, notify.WithChannel(sms), …)
//
// The text comes from the type's sms.txt; the number from
// Recipient.Phone, in E.164 (+5511999999999).
package twilio

import (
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

// Config of the Twilio account.
type Config struct {
	AccountSID string `env:"TWILIO_ACCOUNT_SID"`
	AuthToken  string `env:"TWILIO_AUTH_TOKEN"`
	// From is the sender number (E.164) …
	From string `env:"TWILIO_FROM"`
	// … or a Messaging Service, which picks the sender.
	MessagingServiceSID string `env:"TWILIO_MESSAGING_SERVICE_SID"`
	// BaseURL overrides https://api.twilio.com (tests).
	BaseURL string
	// HTTPClient overrides the client (default: 15s timeout).
	HTTPClient *http.Client
}

// Channel implements notify.Channel for notify.SMS.
type Channel struct {
	cfg  Config
	http *http.Client
}

var (
	e164   = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
	sidRE  = regexp.MustCompile(`^AC[0-9a-fA-F]{32}$`)
	msidRE = regexp.MustCompile(`^MG[0-9a-fA-F]{32}$`)
)

// ValidPhone reports whether p is an E.164 number.
func ValidPhone(p string) bool { return e164.MatchString(p) }

// New validates cfg.
func New(cfg Config) (*Channel, error) {
	switch {
	case !sidRE.MatchString(cfg.AccountSID):
		return nil, errors.New("twilio: AccountSID (TWILIO_ACCOUNT_SID) must look like AC + 32 hex digits")
	case cfg.AuthToken == "":
		return nil, errors.New("twilio: AuthToken (TWILIO_AUTH_TOKEN) is required")
	case cfg.MessagingServiceSID == "" && !ValidPhone(cfg.From):
		return nil, errors.New("twilio: From (E.164) or MessagingServiceSID is required")
	case cfg.MessagingServiceSID != "" && !msidRE.MatchString(cfg.MessagingServiceSID):
		return nil, errors.New("twilio: MessagingServiceSID must look like MG + 32 hex digits")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.twilio.com"
	}
	cfg.BaseURL = strings.TrimSuffix(cfg.BaseURL, "/")
	c := &Channel{cfg: cfg, http: cfg.HTTPClient}
	if c.http == nil {
		c.http = &http.Client{Timeout: 15 * time.Second}
	}
	return c, nil
}

func (*Channel) Name() notify.ChannelName { return notify.SMS }

// permanentCodes are Twilio errors about the number or the account that
// retrying will not fix.
var permanentCodes = map[int]bool{
	21211: true,                           // invalid To
	21408: true,                           // region not enabled
	21610: true,                           // recipient replied STOP
	21612: true,                           // cannot route to this number
	21614: true,                           // not a mobile number
	21606: true,                           // From cannot send
	21659: true,                           // From is not a Twilio number
	20003: true,                           // authentication
	30003: true, 30005: true, 30006: true, // unreachable, unknown, landline
}

// maxBody bounds the text (Twilio's limit is 1600 characters).
const maxBody = 1600

// Deliver sends the SMS. Twilio has no idempotency key: a retry after a
// lost response may send twice.
func (c *Channel) Deliver(ctx context.Context, m *notify.Message) error {
	to := m.Recipient.Phone
	if !ValidPhone(to) {
		return notify.Permanent(errors.New("twilio: recipient has no E.164 phone number"))
	}
	body := strings.TrimSpace(m.Body)
	if body == "" {
		body = strings.TrimSpace(m.Text)
	}
	if body == "" {
		return notify.Permanent(errors.New("twilio: empty message"))
	}
	if r := []rune(body); len(r) > maxBody {
		body = string(r[:maxBody-1]) + "…"
	}
	form := url.Values{"To": {to}, "Body": {body}}
	if c.cfg.MessagingServiceSID != "" {
		form.Set("MessagingServiceSid", c.cfg.MessagingServiceSID)
	} else {
		form.Set("From", c.cfg.From)
	}
	endpoint := c.cfg.BaseURL + "/2010-04-01/Accounts/" + c.cfg.AccountSID + "/Messages.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return notify.Permanent(err)
	}
	req.SetBasicAuth(c.cfg.AccountSID, c.cfg.AuthToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("twilio: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	var apiErr struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &apiErr)
	err = fmt.Errorf("twilio: HTTP %d, code %d", resp.StatusCode, apiErr.Code)
	switch {
	case permanentCodes[apiErr.Code]:
		return notify.Permanent(err)
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return err
	}
	return notify.Permanent(err)
}
