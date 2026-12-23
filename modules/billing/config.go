package billing

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
)

// Owners of customers.
const (
	OwnerTenant  = "tenant"  // one customer per tenant (B2B, multi-tenant apps)
	OwnerAccount = "account" // one customer per account (B2C)
)

// Config is read from BILLING_* (nitro.ConfigOf).
type Config struct {
	// Owner says who pays: "tenant" (default) or "account".
	Owner string `env:"BILLING_OWNER"`
	// Currency of new customers (default BRL). A customer's currency is
	// fixed at creation.
	Currency string `env:"BILLING_CURRENCY"`
	// InvoicePrefix starts invoice numbers (default INV: INV-2026-000001).
	InvoicePrefix string `env:"BILLING_INVOICE_PREFIX"`
	// AppURL is the app's public URL: the base of the pages providers send
	// customers back to.
	AppURL string `env:"BILLING_APP_URL"`
	// DueDays is how long an invoice waits for payment (default 7).
	DueDays int `env:"BILLING_DUE_DAYS"`
	// RetryDays are the payment retries after a failure, in days
	// (default 1,3,5,7); after the last the customer is suspended.
	RetryDays []string `env:"BILLING_RETRY_DAYS"`
	// TrialNotice is how long before a trial ends subscription.trial_will_end
	// goes out (default 72h).
	TrialNotice time.Duration `env:"BILLING_TRIAL_NOTICE"`
	// RoundInterval is how often Start runs the billing round (default 1m).
	RoundInterval time.Duration `env:"BILLING_ROUND_INTERVAL"`
	// MaxUsage caps one RecordUsage call, in milli-units (default 10^12).
	MaxUsage int64 `env:"BILLING_MAX_USAGE"`
	// Development enables the manual provider's +pay/+fail shortcuts.
	// Never in production.
	Development bool `env:"BILLING_DEVELOPMENT"`

	currency  domain.Currency
	retryDays []int
}

func (c *Config) defaults() error {
	switch c.Owner {
	case "":
		c.Owner = OwnerTenant
	case OwnerTenant, OwnerAccount:
	default:
		return errors.New("billing: Config.Owner (BILLING_OWNER) is tenant or account")
	}
	if c.Currency == "" {
		c.Currency = "BRL"
	}
	cur, err := domain.ParseCurrency(c.Currency)
	if err != nil {
		return fmt.Errorf("billing: BILLING_CURRENCY: %w", err)
	}
	c.currency = cur
	if c.InvoicePrefix == "" {
		c.InvoicePrefix = "INV"
	}
	if len(c.InvoicePrefix) > 16 || strings.ContainsAny(c.InvoicePrefix, " \t\r\n") {
		return errors.New("billing: BILLING_INVOICE_PREFIX: up to 16 characters, no spaces")
	}
	c.AppURL = strings.TrimRight(c.AppURL, "/")
	if c.DueDays == 0 {
		c.DueDays = 7
	}
	if c.DueDays < 0 || c.DueDays > 90 {
		return errors.New("billing: BILLING_DUE_DAYS is 1 to 90")
	}
	c.retryDays = []int{1, 3, 5, 7}
	if len(c.RetryDays) > 0 {
		c.retryDays = nil
		prev := 0
		for _, s := range c.RetryDays {
			d, err := strconv.Atoi(strings.TrimSpace(s))
			if err != nil || d <= prev || d > 90 {
				return errors.New("billing: BILLING_RETRY_DAYS: increasing days, 1 to 90")
			}
			c.retryDays, prev = append(c.retryDays, d), d
		}
	}
	if c.TrialNotice == 0 {
		c.TrialNotice = 72 * time.Hour
	}
	if c.RoundInterval == 0 {
		c.RoundInterval = time.Minute
	}
	if c.RoundInterval < time.Second {
		return errors.New("billing: BILLING_ROUND_INTERVAL is at least 1s")
	}
	if c.MaxUsage == 0 {
		c.MaxUsage = 1_000_000_000_000
	}
	return nil
}
