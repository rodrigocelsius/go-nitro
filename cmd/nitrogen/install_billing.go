package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var billingProviders = []string{"manual", "stripe", "asaas", "mercadopago"}

// installBilling wires billing: BILLING_* and the provider's keys in .env, a
// Billing field in config, internal/billing with an example catalog and the
// setup (store, provider, routes, the periodic round), and the call in main.
// With a SQL engine billing lives in the database (billing/sqlstore); with
// identity the owner's routes are mounted at /billing and the operators' at
// /admin/billing (money actions need sudo); with notify, invoices, failed
// payments and trial ends are e-mailed; with webhooks, billing events reach
// the tenant's endpoints.
func installBilling(args []string) {
	provider := "manual"
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--provider" && i+1 < len(args):
			i++
			provider = strings.ToLower(args[i])
		case strings.HasPrefix(a, "--provider="):
			provider = strings.ToLower(strings.TrimPrefix(a, "--provider="))
		default:
			fmt.Fprintln(os.Stderr, "usage: nitrogen install billing [--provider manual|stripe|asaas|mercadopago]")
			os.Exit(1)
		}
	}
	known := false
	for _, p := range billingProviders {
		known = known || p == provider
	}
	if !known {
		fmt.Fprintf(os.Stderr, "nitrogen: unknown billing provider %q (manual, stripe, asaas or mercadopago)\n", provider)
		os.Exit(1)
	}
	sql := mainUsesSQL()
	ident := identityInstalled()
	ntf := mainCalls("notify.Setup(")
	wh := mainCalls("webhooks.Setup(")

	env := map[string]string{"BILLING_CURRENCY": "BRL", "BILLING_APP_URL": "http://localhost:8080", "BILLING_DEVELOPMENT": "true"}
	example := map[string]string{"BILLING_OWNER": "", "BILLING_CURRENCY": "BRL", "BILLING_APP_URL": "", "BILLING_DEVELOPMENT": "false"}
	switch provider {
	case "manual":
		env["BILLING_MANUAL_SECRET"] = randomDevPassword() + randomDevPassword()
		example["BILLING_MANUAL_SECRET"] = ""
	case "stripe":
		for _, k := range []string{"STRIPE_SECRET_KEY", "STRIPE_WEBHOOK_SECRET"} {
			env[k], example[k] = "", ""
		}
	case "asaas":
		env["ASAAS_API_KEY"], env["ASAAS_WEBHOOK_TOKEN"], env["ASAAS_BASE_URL"] = "", randomDevPassword()+randomDevPassword(), "https://api-sandbox.asaas.com/v3"
		example["ASAAS_API_KEY"], example["ASAAS_WEBHOOK_TOKEN"], example["ASAAS_BASE_URL"] = "", "", ""
	case "mercadopago":
		for _, k := range []string{"MERCADOPAGO_ACCESS_TOKEN", "MERCADOPAGO_WEBHOOK_SECRET"} {
			env[k], example[k] = "", ""
		}
	}
	if err := appendEnvVars(".env", env); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: .env: %v\n", err)
	}
	if err := appendEnvVars(".env.example", example); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: .env.example: %v\n", err)
	}
	fmt.Println("nitrogen: updated .env, .env.example (BILLING_*, " + provider + " keys)")

	mods := []string{"modules/billing"}
	if sql {
		mods = append(mods, "modules/billing/sqlstore")
	}
	requireNitroModules(mods...)
	patchConfigField("billing.Config", "\tBilling billing.Config // BILLING_*", `"github.com/rodrigocelsius/go-nitro/modules/billing/v3"`, "Billing")
	writeBillingStub(provider, sql, ident, ntf, wh)
	if ident {
		patchRolesBilling()
	}

	store := "memory (run `nitrogen install postgresql` first, then this again, to keep billing in the database)"
	if sql {
		store = "SQL (tables bil_*, migrated at boot)"
	}
	fmt.Println("nitrogen: billing ready — plans in internal/billing/plans.go, provider " + provider + ", store: " + store)
	if ident {
		fmt.Println("nitrogen: owner routes at /billing (billing.read / billing.manage), operators at /admin/billing (billing.admin + sudo)")
	} else {
		fmt.Println("nitrogen: tip — run `nitrogen install identity` and then this again to mount /billing and /admin/billing")
	}
	fmt.Printf("nitrogen: provider webhooks at POST /billing/webhooks/%s — set it up as billing/PROVIDERS.md says\n", provider)
	fmt.Println("nitrogen: tip — guard routes with b.Require(\"feature\"), b.Within(\"projects\", count) and b.RequireActive(); record usage with b.RecordUsage(ctx, owner, meter, milli, key)")
	if !ntf {
		fmt.Println("nitrogen: tip — with `nitrogen install notify` first, invoices and failed payments are e-mailed")
	}
}

// mainCalls reports whether cmd/server/main.go calls fn.
func mainCalls(fn string) bool {
	b, err := os.ReadFile("cmd/server/main.go")
	return err == nil && strings.Contains(string(b), fn)
}

func writeBillingStub(provider string, sql, ident, ntf, wh bool) {
	mod := modulePath()
	if !(hasInternalLayout() && mod != "") {
		fmt.Println("nitrogen: tip — wire billing.New + Start (and Mount) in main (see examples/modules/billing)")
		return
	}
	dir := "internal/billing"
	_ = os.MkdirAll(dir, 0755)
	plans := filepath.Join(dir, "plans.go")
	if _, err := os.Stat(plans); err != nil {
		if err := writeFile(plans, billingPlansStub); err != nil {
			fatalWrite(err)
		}
		fmt.Printf("nitrogen: wrote %s\n", plans)
	}
	path := filepath.Join(dir, "setup.go")
	if _, err := os.Stat(path); err == nil {
		fmt.Printf("nitrogen: %s exists — left as is\n", path)
	} else {
		if err := writeFile(path, billingSetupSource(mod, provider, sql, ident, ntf, wh)); err != nil {
			fatalWrite(err)
		}
		fmt.Printf("nitrogen: wrote %s\n", path)
		if ntf {
			patchNotifyBilling()
		}
		if wh {
			patchWebhooksBilling()
		}
	}
	patchMainBilling(mod, sql, ident, ntf, wh)
}

const billingPlansStub = `package billing

import nitrobilling "github.com/rodrigocelsius/go-nitro/modules/billing/v3"

// Plans is the catalog, checked at boot. Prices are in minor units (49_00
// is R$ 49,00); a plan's price changing creates a new price, and current
// subscriptions keep theirs until they change plan.
var Plans = nitrobilling.Define(
	nitrobilling.Plan("free", nitrobilling.Default(), nitrobilling.Limits{"projects": 1}),
	nitrobilling.Plan("pro",
		nitrobilling.Monthly("BRL", 49_00), nitrobilling.Yearly("BRL", 490_00), nitrobilling.Trial(14),
		nitrobilling.Features("export"), nitrobilling.Limits{"projects": -1},
		// b.RecordUsage(ctx, owner, "api_calls", 1_000, key) counts one call.
		nitrobilling.Metered("api_calls", "call", nitrobilling.PerUnit("BRL", 1_000), nitrobilling.Included(10_000)),
	),
)
`

func billingProviderSource(provider string) (imp, expr string) {
	switch provider {
	case "stripe":
		return `"github.com/rodrigocelsius/go-nitro/modules/billing/v3/stripe"`,
			`&stripe.Provider{Key: os.Getenv("STRIPE_SECRET_KEY"), WebhookSecret: os.Getenv("STRIPE_WEBHOOK_SECRET")}`
	case "asaas":
		return `"github.com/rodrigocelsius/go-nitro/modules/billing/v3/asaas"`,
			`&asaas.Provider{APIKey: os.Getenv("ASAAS_API_KEY"), WebhookToken: os.Getenv("ASAAS_WEBHOOK_TOKEN"), BaseURL: os.Getenv("ASAAS_BASE_URL")}`
	case "mercadopago":
		return `"github.com/rodrigocelsius/go-nitro/modules/billing/v3/mercadopago"`,
			`&mercadopago.Provider{AccessToken: os.Getenv("MERCADOPAGO_ACCESS_TOKEN"), WebhookSecret: os.Getenv("MERCADOPAGO_WEBHOOK_SECRET"),
		NotificationURL: cfg.Billing.AppURL + "/billing/webhooks/mercadopago", ReturnURL: cfg.Billing.AppURL + "/billing"}`
	}
	return `"github.com/rodrigocelsius/go-nitro/modules/billing/v3/manual"`,
		`&manual.Provider{Secret: os.Getenv("BILLING_MANUAL_SECRET"), Development: cfg.Billing.Development}`
}

func billingSetupSource(mod, provider string, sql, ident, ntf, wh bool) string {
	provImp, provExpr := billingProviderSource(provider)
	imports := []string{`"context"`, `"log"`, `"os"`, `"os/signal"`, `"syscall"`, ""}
	imports = append(imports, provImp)
	if sql {
		imports = append(imports, `"github.com/rodrigocelsius/go-nitro/modules/billing/sqlstore/v3"`)
	}
	imports = append(imports, `nitrobilling "github.com/rodrigocelsius/go-nitro/modules/billing/v3"`)
	if sql {
		imports = append(imports, `sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"`)
	}
	if ident {
		imports = append(imports, `"github.com/rodrigocelsius/go-nitro/modules/identity/v3"`, `"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"`)
	}
	if ntf {
		imports = append(imports, `nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"`)
	}
	imports = append(imports, `nitro "github.com/rodrigocelsius/go-nitro/v3"`)
	if wh {
		imports = append(imports, `nitrowh "github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"`)
	}
	imports = append(imports, "", `"`+mod+`/internal/config"`)
	params := []string{"app *nitro.App", "cfg config.Config"}
	if sql {
		params = append(params, "db *sqladapter.DB")
	}
	if ident {
		params = append(params, "id *identity.Identity")
	}
	if ntf {
		params = append(params, "ntf *nitronotify.Notify")
	}
	if wh {
		params = append(params, "wh *nitrowh.Webhooks")
	}
	opts := []string{"nitrobilling.WithPlans(Plans)", "nitrobilling.WithProvider(provider)"}
	if sql {
		opts = append(opts, "nitrobilling.WithStore(sqlstore.New(db))")
	}
	if ident {
		opts = append(opts, "nitrobilling.WithOwnerOf(ownerOf(cfg))")
	}
	var hookArgs, hookParams []string
	if ntf {
		hookArgs, hookParams = append(hookArgs, "ntf"), append(hookParams, "ntf *nitronotify.Notify")
	}
	if wh {
		hookArgs, hookParams = append(hookArgs, "wh"), append(hookParams, "wh *nitrowh.Webhooks")
	}
	if ntf || wh {
		opts = append(opts, "nitrobilling.WithHooks(nitrobilling.Hooks{OnEvent: func(ctx context.Context, e nitrobilling.Event) error {\n\t\t\treturn onEvent(ctx, b, "+
			strings.Join(hookArgs, ", ")+", e)\n\t\t}})")
	}

	var b strings.Builder
	b.WriteString("package billing\n\nimport (\n")
	for _, imp := range imports {
		if imp == "" {
			b.WriteString("\n")
			continue
		}
		b.WriteString("\t" + imp + "\n")
	}
	b.WriteString(")\n\n")
	b.WriteString("// Setup builds billing, mounts its routes and starts the round (closing\n")
	b.WriteString("// periods, issuing invoices, collecting, dunning) and the event delivery.\n")
	if sql {
		b.WriteString("// Billing lives in the bil_* tables (created here, idempotent).\n")
	} else {
		b.WriteString("// Billing lives in memory: run `nitrogen install postgresql` (or sqlite) and\n")
		b.WriteString("// wire billing/sqlstore to keep it across restarts.\n")
	}
	b.WriteString("func Setup(" + strings.Join(params, ", ") + ") *nitrobilling.Billing {\n")
	if sql {
		b.WriteString("\tif err := sqlstore.Migrate(context.Background(), db); err != nil {\n\t\tlog.Fatalf(\"billing: migrate: %v\", err)\n\t}\n")
	}
	b.WriteString("\tprovider := " + provExpr + "\n")
	b.WriteString("\tvar b *nitrobilling.Billing\n")
	b.WriteString("\tb, err := nitrobilling.New(cfg.Billing,\n\t\t" + strings.Join(opts, ",\n\t\t") + ")\n")
	b.WriteString("\tif err != nil {\n\t\tlog.Fatalf(\"billing: %v\", err)\n\t}\n")
	if ident {
		b.WriteString(`	// The owner's billing (plan, subscription, invoices, payment method) and
	// the operators' (customers, credits, refunds…): permissions from
	// identity's authz; money actions need a recent password confirmation.
	authorize := nitrobilling.AuthorizeWith(func(c *nitro.Ctx, perm string) error { return authz.Authorize(c, perm, nil) })
	b.Mount(app, "/billing", nitrobilling.Use(id.Middleware()), authorize,
		nitrobilling.CustomerOf(func(c *nitro.Ctx) (nitrobilling.CustomerInput, error) {
			p := identity.PrincipalFrom(c)
			if p == nil {
				return nitrobilling.CustomerInput{}, nitrobilling.ErrUnauthenticated
			}
			return nitrobilling.CustomerInput{Name: p.Email, Email: p.Email}, nil
		}))
	b.MountAdmin(app, "/admin/billing", nitrobilling.Use(id.Middleware()), authorize, nitrobilling.Sudo(id.RequireSudo()),
		nitrobilling.ActorOf(func(c *nitro.Ctx) string {
			if p := identity.PrincipalFrom(c); p != nil {
				return "account:" + p.AccountID
			}
			return "admin"
		}))
`)
	} else {
		b.WriteString("\t// Provider webhooks; the owner's routes need an owner from the session:\n")
		b.WriteString("\t// run `nitrogen install identity`, then this again, or call\n")
		b.WriteString("\t// b.Mount(app, \"/billing\", …) with nitrobilling.WithOwnerOf(…).\n")
		b.WriteString("\tb.MountWebhooks(app, \"/billing\")\n")
	}
	b.WriteString(`	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		defer stop()
		if err := b.Start(ctx); err != nil {
			log.Printf("billing: %v", err)
		}
	}()
	return b
}
`)
	if ident {
		b.WriteString(`
// ownerOf pays per tenant (BILLING_OWNER=tenant, the default) or per
// account (BILLING_OWNER=account).
func ownerOf(cfg config.Config) func(c *nitro.Ctx) (string, error) {
	return func(c *nitro.Ctx) (string, error) {
		p := identity.PrincipalFrom(c)
		if p == nil {
			return "", nitrobilling.ErrUnauthenticated
		}
		if cfg.Billing.Owner == nitrobilling.OwnerAccount {
			return p.AccountID, nil
		}
		return p.TenantID, nil
	}
}
`)
	}
	if ntf || wh {
		var fn strings.Builder
		fn.WriteString("\n// onEvent forwards billing's events (delivered at least once, after the\n// commit)")
		if ntf {
			fn.WriteString(" to the customer by e-mail")
		}
		if wh {
			if ntf {
				fn.WriteString(" and")
			}
			fn.WriteString(" to the owner's webhook endpoints")
		}
		fn.WriteString(".\nfunc onEvent(ctx context.Context, b *nitrobilling.Billing, " + strings.Join(hookParams, ", ") + ", e nitrobilling.Event) error {\n")
		if wh {
			fn.WriteString(`	switch e.Type {
	case nitrobilling.EventInvoiceFinalized, nitrobilling.EventInvoicePaid, nitrobilling.EventInvoicePaymentFailed,
		nitrobilling.EventSubscriptionCreated, nitrobilling.EventSubscriptionChanged, nitrobilling.EventSubscriptionCanceled:
		if _, err := wh.Publish(ctx, e.OwnerID, e.Type, e.Data, nitrowh.Key(e.ID)); err != nil {
			return err
		}
	}
`)
		}
		if ntf {
			fn.WriteString(`	mail := map[string]string{
		nitrobilling.EventInvoiceFinalized:     "billing.invoice",
		nitrobilling.EventInvoicePaymentFailed: "billing.payment_failed",
		nitrobilling.EventTrialWillEnd:         "billing.trial_ending",
	}[e.Type]
	if mail == "" {
		return nil
	}
	c, err := b.Store().Customer(ctx, e.CustomerID)
	if err != nil || c.Email == "" {
		return err
	}
	var data map[string]any
	if err := json.Unmarshal(e.Data, &data); err != nil {
		return err
	}
	_, err = ntf.Send(ctx, mail, []nitronotify.Recipient{{ID: c.OwnerID, Email: c.Email, Name: c.Name}}, data,
		nitronotify.Key(e.ID))
	return err
`)
		} else {
			fn.WriteString("\treturn nil\n")
		}
		fn.WriteString("}\n")
		src := b.String() + fn.String()
		// The setup needs b inside its own hook: declared before New.
		if ntf {
			src = strings.Replace(src, "import (\n\t\"context\"\n", "import (\n\t\"context\"\n\t\"encoding/json\"\n", 1)
		}
		return src
	}
	return strings.Replace(b.String(), "\tvar b *nitrobilling.Billing\n\tb, err := nitrobilling.New(", "\tb, err := nitrobilling.New(", 1)
}

// patchNotifyBilling declares billing's e-mails in internal/notify (types and
// templates).
func patchNotifyBilling() {
	path := "internal/notify/types.go"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(b)
	if strings.Contains(src, `"billing.invoice"`) || !strings.Contains(src, notifyTypesMarker) {
		return
	}
	decl := `	// billing's e-mails (internal/billing forwards its events).
	nitronotify.Type("billing.invoice", nitronotify.Category("billing"), nitronotify.Channels(nitronotify.Mail),
		nitronotify.Sample(map[string]any{"invoice": map[string]any{"number": "INV-2026-000001", "total": 4900, "currency": "BRL"}})),
	nitronotify.Type("billing.payment_failed", nitronotify.Category("billing"), nitronotify.Channels(nitronotify.Mail), nitronotify.Required(),
		nitronotify.Sample(map[string]any{"invoice": map[string]any{"number": "INV-2026-000001", "total": 4900, "currency": "BRL", "last_error": "card declined"}, "final": false})),
	nitronotify.Type("billing.trial_ending", nitronotify.Category("billing"), nitronotify.Channels(nitronotify.Mail),
		nitronotify.Sample(map[string]any{"subscription": map[string]any{"plan": "pro"}, "trial_end": "2026-01-15T00:00:00Z"})),
`
	src = strings.Replace(src, notifyTypesMarker, decl+notifyTypesMarker, 1)
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: notify types: %v\n", err)
		return
	}
	files := map[string]string{
		"billing.invoice/mail.subject.txt":        "Invoice {{.Data.invoice.number}}\n",
		"billing.invoice/mail.txt":                "Hi {{.Recipient.Name}},\n\ninvoice {{.Data.invoice.number}} was issued: {{.Data.invoice.currency}} {{.Data.invoice.total}} (minor units).\n",
		"billing.payment_failed/mail.subject.txt": "Payment of invoice {{.Data.invoice.number}} failed\n",
		"billing.payment_failed/mail.txt":         "Hi {{.Recipient.Name}},\n\nwe could not collect invoice {{.Data.invoice.number}}: {{.Data.invoice.last_error}}.\n{{if .Data.final}}Your account is suspended until it is paid.{{else}}We will try again soon; please check your payment method.{{end}}\n",
		"billing.trial_ending/mail.subject.txt":   "Your trial ends soon\n",
		"billing.trial_ending/mail.txt":           "Hi {{.Recipient.Name}},\n\nyour {{.Data.subscription.plan}} trial ends at {{.Data.trial_end}}.\n",
	}
	for name, body := range files {
		p := filepath.Join("internal/notify/templates", filepath.FromSlash(name))
		if _, err := os.Stat(p); err == nil {
			continue
		}
		_ = os.MkdirAll(filepath.Dir(p), 0755)
		if err := writeFile(p, body); err != nil {
			fatalWrite(err)
		}
	}
	fmt.Println("nitrogen: internal/notify + billing.invoice, billing.payment_failed, billing.trial_ending (templates to edit)")
}

// patchWebhooksBilling declares billing's events in the webhooks catalog.
func patchWebhooksBilling() {
	path := "internal/webhooks/events.go"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(b)
	end := strings.LastIndex(src, "\n)\n")
	if strings.Contains(src, `"invoice.paid"`) || end < 0 {
		return
	}
	decl := `
	// billing's events (internal/billing publishes them to the owner).
	nitrowh.Event("invoice.finalized", "An invoice was issued", map[string]any{"invoice": map[string]any{"id": "inv_1", "total": 4900}}),
	nitrowh.Event("invoice.paid", "An invoice was paid", map[string]any{"invoice": map[string]any{"id": "inv_1", "total": 4900}}),
	nitrowh.Event("invoice.payment_failed", "A payment attempt failed", map[string]any{"invoice": map[string]any{"id": "inv_1"}, "final": false}),
	nitrowh.Event("subscription.created", "A subscription started", map[string]any{"subscription": map[string]any{"plan": "pro"}}),
	nitrowh.Event("subscription.changed", "A subscription changed", map[string]any{"subscription": map[string]any{"plan": "pro"}}),
	nitrowh.Event("subscription.canceled", "A subscription ended", map[string]any{"subscription": map[string]any{"plan": "pro"}}),`
	src = src[:end] + decl + src[end:]
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: webhooks events: %v\n", err)
		return
	}
	fmt.Println("nitrogen: internal/webhooks/events.go + invoice.* and subscription.* events")
}

// assignSetup makes main keep the value of pkg.Setup(…) and returns its name.
func assignSetup(src *string, pkg, want string) string {
	if v := regexp.MustCompile(`(?m)^\t(\w+) :?= ` + pkg + `\.Setup\(`).FindStringSubmatch(*src); v != nil && v[1] != "_" {
		return v[1]
	}
	*src = regexp.MustCompile(`(?m)^(\t)(?:_ = )?`+pkg+`\.Setup\(`).ReplaceAllString(*src, "${1}"+want+" := "+pkg+".Setup(")
	return want
}

func patchMainBilling(mod string, sql, ident, ntf, wh bool) {
	path := "cmd/server/main.go"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(b)
	if strings.Contains(src, "billing.Setup(") {
		return
	}
	if !strings.Contains(src, "handler.Register(") {
		fmt.Println("nitrogen: tip — call billing.Setup(app, cfg, …) in main")
		return
	}
	if h := fmt.Sprintf("\t%q\n", mod+"/internal/handler"); strings.Contains(src, h) {
		src = strings.Replace(src, h, fmt.Sprintf("\t%q\n", mod+"/internal/billing")+h, 1)
	} else {
		src = addImport(src, fmt.Sprintf("%q", mod+"/internal/billing"))
	}
	args := []string{"app", "cfg"}
	if sql {
		args = append(args, "db")
	}
	if ident {
		args = append(args, assignSetupIdentity(&src))
	}
	if ntf {
		args = append(args, assignSetup(&src, "notify", "ntf"))
	}
	if wh {
		args = append(args, assignSetup(&src, "webhooks", "wh"))
	}
	call := "\tbilling.Setup(" + strings.Join(args, ", ") + ") // b := … and pass it to your use cases (RecordUsage, Require)\n"
	src = strings.Replace(src, "\thandler.Register(", call+"\thandler.Register(", 1)
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: main: %v\n", err)
		return
	}
	fmt.Println("nitrogen: wired billing.Setup in cmd/server/main.go")
}

// assignSetupIdentity makes main keep identity's value (id) and returns its name.
func assignSetupIdentity(src *string) string {
	re := regexp.MustCompile(`(?m)^(\t)(?:_ = )?auth\.SetupIdentity\(`)
	if !regexp.MustCompile(`(?m)^\t\w+ :?= auth\.SetupIdentity\(`).MatchString(*src) || strings.Contains(*src, "_ = auth.SetupIdentity(") {
		*src = re.ReplaceAllString(*src, "${1}id := auth.SetupIdentity(")
	}
	if v := regexp.MustCompile(`(?m)^\t(\w+) :?= auth\.SetupIdentity\(`).FindStringSubmatch(*src); v != nil {
		return v[1]
	}
	return "id"
}

// patchRolesBilling declares billing's permissions in the identity's
// catalog; admin's "*" covers them.
func patchRolesBilling() {
	path := "internal/auth/roles.go"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(b)
	if strings.Contains(src, `"billing"`) || !strings.Contains(src, "authz.Define(\n") {
		return
	}
	src = strings.Replace(src, "authz.Define(\n", "authz.Define(\n\tauthz.Resource(\"billing\", \"read\", \"manage\", \"admin\"),\n", 1)
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: roles: %v\n", err)
		return
	}
	fmt.Println("nitrogen: internal/auth/roles.go + billing.read, billing.manage, billing.admin (grant read/manage to the roles that pay)")
}
