package main

import (
	"regexp"
	"strings"
)

// identityRoutes are the routes identity's Mount registers (relative to its
// prefix); identityAdminRoutes are MountAdmin's. TestIdentityRouteTables
// keeps both in step with identity/http.go and identity/admin.go. Routes
// behind a Config switch or option (/login/email*, /oauth/*, passkeys) are listed: the scan cannot see it.
var identityRoutes = [][2]string{
	{"POST", "/register"}, {"POST", "/verify-email"}, {"POST", "/verify-email/resend"},
	{"POST", "/login"}, {"POST", "/refresh"}, {"POST", "/password/forgot"}, {"POST", "/password/reset"},
	{"POST", "/email/confirm"}, {"POST", "/login/mfa"}, {"POST", "/login/email"}, {"POST", "/login/email/verify"},
	{"GET", "/oauth/:provider"}, {"GET", "/oauth/:provider/callback"}, {"POST", "/oauth/exchange"},
	{"POST", "/oauth/:provider/link"}, {"GET", "/identities"}, {"DELETE", "/identities/:id"},
	{"POST", "/login/passkey/begin"}, {"POST", "/login/passkey/finish"},
	{"GET", "/passkeys"}, {"POST", "/passkeys/begin"}, {"POST", "/passkeys"}, {"DELETE", "/passkeys/:id"},
	{"POST", "/logout"}, {"POST", "/logout-all"},
	{"GET", "/me"}, {"PATCH", "/me"}, {"DELETE", "/me"},
	{"POST", "/password/change"}, {"POST", "/email/change"}, {"POST", "/confirm-password"},
	{"GET", "/me/activity"}, {"POST", "/tenant"},
	{"GET", "/mfa"}, {"POST", "/mfa/totp"}, {"POST", "/mfa/totp/confirm"}, {"DELETE", "/mfa/totp"},
	{"POST", "/mfa/recovery-codes"},
	{"GET", "/sessions"}, {"DELETE", "/sessions/:id"},
}

var identityAdminRoutes = [][2]string{
	{"GET", "/accounts"}, {"GET", "/accounts/:id"},
	{"POST", "/accounts/:id/roles"}, {"DELETE", "/accounts/:id/roles/:role"},
	{"POST", "/accounts/:id/disable"}, {"POST", "/accounts/:id/enable"},
}

var identityMountRE = regexp.MustCompile(`^\w+\.(Mount|MountAdmin)\(\s*(\w+)\s*,\s*"([^"]*)"`)

// identityMountRoutes expands id.Mount(app, "/auth") and
// id.MountAdmin(app, "/admin", perm) in a file that imports identity.
func identityMountRoutes(src, line string, routerVars map[string]bool) []scannedRoute {
	m := identityMountRE.FindStringSubmatch(line)
	if m == nil || !routerVars[m[2]] || !strings.Contains(src, `"github.com/rodrigocelsius/go-nitro/identity/v2"`) {
		return nil
	}
	prefix := "/" + strings.Trim(m[3], "/")
	if prefix == "/" {
		prefix = ""
	}
	table := identityRoutes
	if m[1] == "MountAdmin" {
		table = identityAdminRoutes
	}
	out := make([]scannedRoute, 0, len(table)+1)
	for _, r := range table {
		out = append(out, scannedRoute{method: r[0], path: prefix + r[1]})
	}
	if m[1] == "Mount" {
		out = append(out, scannedRoute{method: "GET", path: "/.well-known/jwks.json"})
	}
	return out
}
