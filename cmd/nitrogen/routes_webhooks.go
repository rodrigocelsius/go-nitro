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

// mountedModule is a go-nitro module whose value mounts a route table.
type mountedModule struct {
	importRE *regexp.Regexp
	pkg      string // default package name
	typ      string // the value's type (also built by pkg.New)
	routes   [][2]string
}

func moduleImportRE(path string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^\s*(?:import\s+)?(\w+)?\s*` + regexp.QuoteMeta(`"`+path+`"`))
}

var (
	mountRE        = regexp.MustCompile(`^(\w+)\.Mount\(\s*(\w+)\s*,\s*"([^"]*)"`)
	mountedModules = []mountedModule{
		{moduleImportRE("github.com/rodrigocelsius/go-nitro/webhooks/v2"), "webhooks", "Webhooks", webhooksRoutes},
		{moduleImportRE("github.com/rodrigocelsius/go-nitro/notify/v2"), "notify", "Notify", notifyRoutes},
	}
)

// webhooksMountRoutes expands wh.Mount(app, "/webhooks") when wh is a
// *webhooks.Webhooks of the file (built by webhooks.New or typed so), and
// n.Mount(app, "/notifications", …) for a *notify.Notify likewise.
func webhooksMountRoutes(src, line string, routerVars map[string]bool) []scannedRoute {
	m := mountRE.FindStringSubmatch(line)
	if m == nil || !routerVars[m[2]] {
		return nil
	}
	for _, mod := range mountedModules {
		imp := mod.importRE.FindStringSubmatch(src)
		if imp == nil {
			continue
		}
		pkg := imp[1]
		if pkg == "" {
			pkg = mod.pkg
		}
		recv := regexp.MustCompile(`\b` + regexp.QuoteMeta(m[1]) + `\b[^\n]*\b` + regexp.QuoteMeta(pkg) + `\.(New\(|` + mod.typ + `\b)`)
		if !recv.MatchString(src) {
			continue
		}
		prefix := "/" + strings.Trim(m[3], "/")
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
