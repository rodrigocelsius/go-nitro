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

const webhooksImport = `"github.com/rodrigocelsius/go-nitro/webhooks/v2"`

var (
	webhooksMountRE  = regexp.MustCompile(`^(\w+)\.Mount\(\s*(\w+)\s*,\s*"([^"]*)"`)
	webhooksImportRE = regexp.MustCompile(`(?m)^\s*(?:import\s+)?(\w+)?\s*` + regexp.QuoteMeta(webhooksImport))
)

// webhooksMountRoutes expands wh.Mount(app, "/webhooks") when wh is a
// *webhooks.Webhooks of the file (built by webhooks.New or typed so).
func webhooksMountRoutes(src, line string, routerVars map[string]bool) []scannedRoute {
	m := webhooksMountRE.FindStringSubmatch(line)
	if m == nil || !routerVars[m[2]] {
		return nil
	}
	imp := webhooksImportRE.FindStringSubmatch(src)
	if imp == nil {
		return nil
	}
	pkg := imp[1]
	if pkg == "" {
		pkg = "webhooks"
	}
	recv := regexp.MustCompile(`\b` + regexp.QuoteMeta(m[1]) + `\b[^\n]*\b` + regexp.QuoteMeta(pkg) + `\.(New\(|Webhooks\b)`)
	if !recv.MatchString(src) {
		return nil
	}
	prefix := "/" + strings.Trim(m[3], "/")
	if prefix == "/" {
		prefix = ""
	}
	out := make([]scannedRoute, 0, len(webhooksRoutes))
	for _, r := range webhooksRoutes {
		out = append(out, scannedRoute{method: r[0], path: prefix + r[1]})
	}
	return out
}
