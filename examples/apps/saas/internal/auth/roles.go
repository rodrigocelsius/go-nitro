package auth

import (
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
)

// Perms is the permission catalog: resource.action. Declare each Resource
// command as an action too (authz.ResourceGuard checks it).
var Perms = authz.Define(append(identity.OrgResources(),
	authz.Resource("billing", "read", "manage", "admin"),
	authz.Resource("webhooks", "read", "manage"),
	authz.Resource("notifications", "manage"),
	authz.Resource("users", "manage"),
	authz.Resource("reports", "read"),
)...)

// Roles grant permissions ("resource.*" or "*" for all). Assign them with
// POST /admin/accounts/:id/roles or id.AssignRole; an unknown permission
// fails the boot.
//
// An organization (POST /auth/orgs) is a tenant: its creator gets "owner",
// which runs the tenant's billing, webhooks and notifications. "admin" is
// global (the app's operators: /admin/accounts, /admin/billing).
var Roles = authz.Roles{
	"admin":  {"*"},
	"owner":  {"orgs.*", "members.*", "api_keys.*", "billing.read", "billing.manage", "webhooks.*", "notifications.*", "reports.read"},
	"member": {"reports.read", "billing.read", "webhooks.read"},
}
