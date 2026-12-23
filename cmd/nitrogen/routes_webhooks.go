package main

import (
	"regexp"
	"strings"
)

// webhooksRoutes are the routes webhooks' Mount registers (relative to its
// prefix). TestWebhooksRouteTable keeps it in step with webhooks/http.go.
var webhooksRoutes = [][2]string{
	{"GET", "/event-types"},
	{"GET", "/endpoints"}, {"POST", "/endpoints"},
	{"GET", "/endpoints/:id"}, {"PATCH", "/endpoints/:id"}, {"DELETE", "/endpoints/:id"},
	{"POST", "/endpoints/:id/rotate-secret"}, {"POST", "/endpoints/:id/enable"}, {"POST", "/endpoints/:id/disable"},
	{"POST", "/endpoints/:id/test"}, {"POST", "/endpoints/:id/recover"},
	{"GET", "/messages"}, {"GET", "/messages/:id"}, {"GET", "/messages/:id/attempts"},
	{"POST", "/messages/:id/resend"},
}

// notifyRoutes are the routes notify's Mount registers (the admin ones only
// with TenantOf + AuthorizeWith; listed always). TestNotifyRouteTable keeps
// it in step with notify/http.go.
var notifyRoutes = [][2]string{
	{"GET", "/unsubscribe"}, {"POST", "/unsubscribe"},
	{"GET", "/"}, {"GET", "/unread-count"}, {"POST", "/read-all"}, {"GET", "/stream"},
	{"GET", "/preferences"}, {"PUT", "/preferences"},
	{"GET", "/devices"}, {"GET", "/devices/config"}, {"POST", "/devices"}, {"DELETE", "/devices/:id"},
	{"POST", "/:id/read"}, {"DELETE", "/:id"},
	{"GET", "/chat-targets"}, {"POST", "/chat-targets"}, {"DELETE", "/chat-targets/:id"},
	{"GET", "/deliveries"}, {"POST", "/deliveries/:id/resend"},
}

// billingRoutes, billingAdminRoutes and billingWebhookRoutes are the routes
// billing's Mount, MountAdmin and MountWebhooks register.
// TestBillingRouteTable keeps them in step with billing/routes.go and
// billing/admin.go.
var (
	billingWebhookRoutes = [][2]string{{"POST", "/webhooks/:provider"}}
	billingRoutes        = [][2]string{
		{"GET", "/plans"}, {"POST", "/webhooks/:provider"},
		{"GET", "/"}, {"GET", "/invoices"}, {"GET", "/invoices/:id"}, {"GET", "/usage"},
		{"PUT", "/customer"}, {"POST", "/subscription"}, {"POST", "/subscription/cancel"}, {"POST", "/subscription/resume"},
		{"POST", "/coupon"}, {"POST", "/payment-method"}, {"POST", "/invoices/:id/pay"},
	}
	billingAdminRoutes = [][2]string{
		{"GET", "/customers"}, {"GET", "/customers/:owner"}, {"PUT", "/customers/:owner/spend-limit"}, {"PUT", "/customers/:owner/status"},
		{"POST", "/customers/:owner/credits"}, {"POST", "/customers/:owner/charges"}, {"POST", "/customers/:owner/invoice-now"},
		{"GET", "/invoices"}, {"GET", "/invoices/:id"}, {"POST", "/invoices/:id/mark-paid"}, {"POST", "/invoices/:id/void"},
		{"POST", "/invoices/:id/refund"}, {"GET", "/coupons"}, {"POST", "/coupons"}, {"POST", "/round"},
	}
)

// mountedModule is a go-nitro module whose value mounts a route table.
type mountedModule struct {
	importRE *regexp.Regexp
	pkg      string // default package name
	typ      string // the value's type (also built by pkg.New)
	method   string // Mount, MountAdmin…
	routes   [][2]string
}

func moduleImportRE(path string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^\s*(?:import\s+)?(\w+)?\s*` + regexp.QuoteMeta(`"`+path+`"`))
}

var (
	mountRE        = regexp.MustCompile(`^(\w+)\.(Mount|MountAdmin|MountWebhooks)\(\s*(\w+)\s*,\s*"([^"]*)"`)
	billingImport  = moduleImportRE("github.com/rodrigocelsius/go-nitro/modules/billing/v3")
	mountedModules = []mountedModule{
		{moduleImportRE("github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"), "webhooks", "Webhooks", "Mount", webhooksRoutes},
		{moduleImportRE("github.com/rodrigocelsius/go-nitro/modules/notify/v3"), "notify", "Notify", "Mount", notifyRoutes},
		{billingImport, "billing", "Billing", "Mount", billingRoutes},
		{billingImport, "billing", "Billing", "MountAdmin", billingAdminRoutes},
		{billingImport, "billing", "Billing", "MountWebhooks", billingWebhookRoutes},
	}
)

// webhooksMountRoutes expands wh.Mount(app, "/webhooks") when wh is a
// *webhooks.Webhooks of the file (built by webhooks.New or typed so), and
// n.Mount(app, "/notifications", …) for a *notify.Notify likewise.
func webhooksMountRoutes(src, line string, routerVars map[string]bool) []scannedRoute {
	m := mountRE.FindStringSubmatch(line)
	if m == nil || !routerVars[m[3]] {
		return nil
	}
	for _, mod := range mountedModules {
		if mod.method != m[2] {
			continue
		}
		imp := mod.importRE.FindStringSubmatch(src)
		if imp == nil {
			continue
		}
		pkg := imp[1]
		if pkg == "" {
			pkg = mod.pkg
		}
		// x, err := pkg.New(…) / x := pkg.New(…) / x *pkg.Type (a parameter or var).
		v, p := regexp.QuoteMeta(m[1]), regexp.QuoteMeta(pkg)
		recv := regexp.MustCompile(`\b` + v + `(?:\s*,\s*\w+)?\s*:?=\s*` + p + `\.New\(|\b` + v + `\s+\*?` + p + `\.` + mod.typ + `\b`)
		if !recv.MatchString(src) {
			continue
		}
		prefix := "/" + strings.Trim(m[4], "/")
		if prefix == "/" {
			prefix = ""
		}
		out := make([]scannedRoute, 0, len(mod.routes))
		for _, r := range mod.routes {
			path := prefix + r[1]
			if r[1] == "/" && prefix != "" {
				path = prefix
			}
			out = append(out, scannedRoute{method: r[0], path: path})
		}
		return out
	}
	return nil
}
