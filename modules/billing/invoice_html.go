package billing

import (
	"bytes"
	"embed"
	"html/template"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/billing/v3/domain"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

//go:embed templates/invoice.html
var templateFS embed.FS

var invoiceTmpl = template.Must(template.New("invoice.html").Funcs(template.FuncMap{
	"date": func(v any) string {
		switch t := v.(type) {
		case time.Time:
			return t.UTC().Format("2006-01-02")
		case *time.Time:
			if t != nil {
				return t.UTC().Format("2006-01-02")
			}
		}
		return ""
	},
	"qty":   func(milli int64) string { return domain.FormatMilli(milli) },
	"money": func(int64) string { return "" }, // replaced per invoice
}).ParseFS(templateFS, "templates/invoice.html"))

// RenderInvoice writes the invoice as a standalone HTML page (print it to
// PDF). Every value is escaped; links are only https (or the app's URL).
func (b *Billing) RenderInvoice(inv *Invoice, c *Customer) ([]byte, error) {
	t, err := invoiceTmpl.Clone()
	if err != nil {
		return nil, err
	}
	t.Funcs(template.FuncMap{"money": func(v int64) string { return domain.Format(inv.Currency, v) }})
	pay := inv.PaymentURL
	if !strings.HasPrefix(pay, "https://") && !(b.cfg.AppURL != "" && strings.HasPrefix(pay, b.cfg.AppURL+"/")) {
		pay = ""
	}
	var buf bytes.Buffer
	err = t.Execute(&buf, map[string]any{"Title": "Invoice", "Invoice": inv, "Customer": c, "PayURL": pay})
	return buf.Bytes(), err
}

func (b *Billing) renderInvoice(c *nitro.Ctx, inv *Invoice) error {
	cu, err := b.store.Customer(c.Context(), inv.CustomerID)
	if err != nil {
		return err
	}
	page, err := b.RenderInvoice(inv, cu)
	if err != nil {
		return err
	}
	c.SetHeader("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	c.SetHeader("Referrer-Policy", "no-referrer")
	c.SetHeader("X-Content-Type-Options", "nosniff")
	return c.Bytes(200, page, "text/html; charset=utf-8")
}
