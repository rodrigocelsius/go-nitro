package nitro

import (
	"context"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/core/v3/usecases"
)

// CRUD action names for ResourceConfig.Only / Except / Replace.
const (
	ActionList   = "list"
	ActionGet    = "get"
	ActionCreate = "create"
	ActionUpdate = "update"
	ActionDelete = "delete"
)

// ResourceConfig is the single public configuration for Resource (preferred over resourceOpts).
type ResourceConfig struct {
	// NoCache disables every Resource cache, including the read-through on
	// the App cache (Config.Cache / SetCache).
	NoCache bool
	// CacheTTL turns on the per-process L1 cache for FindByID/List with that
	// duration. Zero (default) = no per-process cache: each replica would
	// keep its own copy, stale after a write on another replica. With an App
	// cache configured, reads go through it (shared) without setting this.
	CacheTTL       time.Duration
	AutoID         *bool
	AutoTimestamps *bool
	Filterable     []string
	FilterRules    []FilterRule
	Sortable       []string
	// DefaultSort is used when the request has no ?sort, e.g. "-created_at".
	DefaultSort string

	// DefaultPerPage when ?per_page is omitted (0 → 20).
	DefaultPerPage int
	// MaxPerPage clamps ?per_page (0 → 100).
	MaxPerPage int
	// MaxPage clamps ?page (0 → 10_000).
	MaxPage int
	// MaxFilters caps concurrent Filterable/FilterRules (0 → 16).
	MaxFilters int
	// MaxFilterValueLen truncates filter values (0 → 200).
	MaxFilterValueLen int
	// MaxInMemoryFetch caps in-memory filter/sort window (0 → 2_000).
	MaxInMemoryFetch int

	// StrictQuery answers 400 to a list request with a query parameter the
	// Resource does not know (UNKNOWN_QUERY_PARAM) or a ?sort field outside
	// Sortable (INVALID_SORT), instead of ignoring it — a typo in a filter
	// name otherwise returns the unfiltered list.
	StrictQuery bool
	// AllowQuery lists extra query parameters StrictQuery tolerates
	// (read by middlewares, cache busters, …).
	AllowQuery []string
	// CursorPaging turns on cursor (keyset) paging next to ?page: list
	// responses carry next_cursor while there is a next page, and
	// ?cursor=<token> (or ?cursor=start) continues from that row without
	// OFFSET or COUNT — deep pages cost the same as the first one, and rows
	// inserted while paging neither repeat nor go missing. The cursor
	// response is {items, per_page, next_cursor, has_more}. Sort columns
	// must be NOT NULL.
	CursorPaging bool

	Middleware      []Handler
	ReadMiddleware  []Handler
	WriteMiddleware []Handler

	// Public acknowledges intentional unauthenticated CRUD (list/get/create/
	// update/delete). Prefer app.SetDefaultResourceMiddleware(JWT…) so
	// Resources inherit auth; use Public only for consciously open APIs.
	// In EnvProduction, missing auth without Public stops Listen unless
	// Config.Security.AllowUnauthenticatedResources.
	Public bool

	// AcceptCamelQuery accepts both snake_case and camelCase query params for
	// Filterable / FilterRules / sort (e.g. ?artistId= and ?artist_id=).
	// nil = true (default on). Set to a false pointer to opt out.
	AcceptCamelQuery *bool

	// Aliases mounts the same Resource on additional path prefixes.
	Aliases []string
	// ExtraRoutes extra routes under the prefix (registered before :id).
	ExtraRoutes []ResourceExtraRoute

	// Only declares which CRUD actions to register (list|get|create|update|delete).
	// Empty = all 5 actions (convention). Use when the Resource should not expose everything.
	Only []string
	// Except removes actions from the default set (ignored if Only is set).
	Except []string
	// Replace swaps the handler of a default action (targeted change without leaving Resource).
	Replace map[string]Handler

	// Cache + CacheBustPattern invalidates the key pattern in OnMutate automatically.
	Cache            Cache
	CacheBustPattern string

	// PatchMerge (nil=true) merges PATCH onto the existing entity.
	PatchMerge *bool

	// BeforeWrite runs on create and update after readonly/computed reset and
	// defaults, before BeforeCreate / BeforeUpdate. Prefer BeforeWrite when the
	// same normalize/denorm logic applies to both verbs.
	BeforeWrite func(ctx context.Context, entity any) error

	BeforeCreate func(ctx context.Context, entity any) error
	BeforeUpdate func(ctx context.Context, entity any) error
	AfterCreate  func(ctx context.Context, entity any) error
	AfterUpdate  func(ctx context.Context, entity any) error
	AfterDelete  func(ctx context.Context, id any) error
	// BeforeDelete runs after the access check, before the row is deleted —
	// validate ("customer has open invoices") or cascade in the same tx.
	BeforeDelete func(ctx context.Context, id any) error
	OnMutate     func(ctx context.Context, action string, entityOrID any) error
	// AfterCommit runs once the write and all hooks committed, outside the
	// transaction: publish an event, send an e-mail, call another service.
	// It cannot fail the request (the data is already saved).
	AfterCommit func(ctx context.Context, action string, entityOrID any)

	// NoTx opts out of the transactional write path. By convention, when the
	// repository supports transactions (BLinq Store / sqladapter) and any
	// write hook (BeforeWrite, Before*/After*, OnMutate) or Command is set,
	// each write runs load + hooks + SQL + OnMutate in one transaction: a hook
	// error rolls the write back, and every Store call made with the hook's
	// ctx joins it. Transient conflicts answer 409 {"code":"tx_conflict"}.
	NoTx bool

	// OwnerCheck, when set, runs after Get/Update/Delete load the entity by
	// :id and before it is returned/mutated/removed — return false to deny
	// access (responds 404, not 403, so an unauthorized caller can't tell
	// "not yours" from "does not exist"). app.Resource's CRUD does not
	// scope by owner/tenant by default; use this to close that IDOR gap:
	//
	//	OwnerCheck: func(c *nitro.Ctx, entity any) bool {
	//	    return entity.(*Order).UserID == c.UserID()
	//	}
	OwnerCheck func(c *Ctx, entity any) bool

	// TenantColumn is the JSON/db field used with TenantScope (default
	// "tenant_id"). Models embedding nitro.TenantModel already use that name.
	TenantColumn string
	// TenantScope scopes List/Get/Create/Update/Delete to one tenant.
	//
	// Convention: when the model has a tenant column (embed nitro.TenantModel
	// or add a `tenant_id` field) and TenantScope is nil, Resource applies
	// TenantFromCtx() automatically — the tenant comes from the authenticated
	// token (claim tenant_id / tenantId / tid / org_id) and requests without a
	// tenant are rejected (401). Set NoTenantScope to opt out.
	// Prefer nitro.TenantFromCtx() after TenantMiddleware. Combined with
	// OwnerCheck via AND. See docs/guide/resource-security.md.
	//
	//	TenantScope: nitro.TenantFromCtx(),
	TenantScope func(c *Ctx) (tenantID any, ok bool)
	// NoTenantScope opts a model that has a tenant column out of the automatic
	// tenant scoping (see the convention on TenantScope), e.g. an admin-only or
	// shared reference table.
	NoTenantScope bool

	// Rules run before every item Command (entity already loaded by :id).
	Rules []ResourceRule
	// Commands are business actions: POST /:id/{name} or POST /{name}.
	Commands []ResourceCommand
	// Queries are named read routes: GET /queries/{name}.
	Queries []ResourceQuery

	// l2ReadThrough is set by the App cache convention (SetCache): reads go
	// through Cache instead of the per-process L1.
	l2ReadThrough bool
}

// ResourceExtraRoute is a custom route under a Resource prefix.
type ResourceExtraRoute struct {
	Method  string  // GET, POST, …
	Path    string  // relative, e.g. "/export"
	Handler Handler // required
	Write   bool    // use WriteMiddleware (+ Middleware)
}

func (c *ResourceConfig) toOpts() resourceOpts {
	o := usecases.DefaultResourceOpts()
	if c == nil {
		return o
	}
	if c.NoCache {
		o.CacheTTL = -1
	} else if c.CacheTTL != 0 {
		o.CacheTTL = c.CacheTTL
	}
	if c.AutoID != nil {
		o.AutoID = *c.AutoID
	}
	if c.AutoTimestamps != nil {
		o.AutoTimestamps = *c.AutoTimestamps
	}
	if c.Filterable != nil {
		o.Filterable = append([]string(nil), c.Filterable...)
	}
	if c.FilterRules != nil {
		o.FilterRules = append([]FilterRule(nil), c.FilterRules...)
	}
	if c.Sortable != nil {
		o.Sortable = append([]string(nil), c.Sortable...)
	}
	o.DefaultSort = c.DefaultSort
	o.DefaultPerPage = c.DefaultPerPage
	o.MaxPerPage = c.MaxPerPage
	o.MaxPage = c.MaxPage
	o.MaxFilters = c.MaxFilters
	o.MaxFilterValueLen = c.MaxFilterValueLen
	o.MaxInMemoryFetch = c.MaxInMemoryFetch
	o.StrictQuery = c.StrictQuery
	o.AllowQuery = append([]string(nil), c.AllowQuery...)
	o.CursorPaging = c.CursorPaging
	o.PatchMerge = c.PatchMerge
	o.AcceptCamelQuery = c.AcceptCamelQuery
	o.BeforeWrite = c.BeforeWrite
	o.BeforeCreate = c.BeforeCreate
	o.BeforeUpdate = c.BeforeUpdate
	o.AfterCreate = c.AfterCreate
	o.AfterUpdate = c.AfterUpdate
	o.AfterDelete = c.AfterDelete
	o.BeforeDelete = c.BeforeDelete
	o.AfterCommit = c.AfterCommit
	if check := c.OwnerCheck; check != nil {
		o.OwnerCheck = func(dc *domain.Ctx, entity any) bool { return check(AsCtx(dc), entity) }
	}

	userOnMutate := c.OnMutate
	if c.Cache != nil && c.CacheBustPattern != "" {
		cacheInst := c.Cache
		pattern := c.CacheBustPattern
		o.OnMutate = func(ctx context.Context, action string, entityOrID any) error {
			Bust(cacheInst, pattern)
			// Bust again after COMMIT: a read between the write and the
			// commit may have re-cached the old rows (no-op outside a tx).
			if domain.InTx(ctx) {
				domain.AfterCommit(ctx, func(context.Context) { Bust(cacheInst, pattern) })
			}
			if userOnMutate != nil {
				return userOnMutate(ctx, action, entityOrID)
			}
			return nil
		}
	} else {
		o.OnMutate = userOnMutate
	}
	o.TenantColumn = c.TenantColumn
	if scope := c.TenantScope; scope != nil {
		o.TenantScope = func(dc *domain.Ctx) (any, bool) { return scope(AsCtx(dc)) }
	}

	return o
}

func (c *ResourceConfig) routeMiddleware(method string) []Handler {
	if c == nil {
		return nil
	}
	n := len(c.Middleware)
	switch method {
	case "GET", "HEAD":
		n += len(c.ReadMiddleware)
	default:
		n += len(c.WriteMiddleware)
	}
	if n == 0 {
		return nil
	}
	out := make([]Handler, 0, n)
	out = append(out, c.Middleware...)
	switch method {
	case "GET", "HEAD":
		out = append(out, c.ReadMiddleware...)
	default:
		out = append(out, c.WriteMiddleware...)
	}
	return out
}

func (c *ResourceConfig) extraMiddleware(write bool) []Handler {
	if c == nil {
		return nil
	}
	out := append([]Handler{}, c.Middleware...)
	if write {
		out = append(out, c.WriteMiddleware...)
	} else {
		out = append(out, c.ReadMiddleware...)
	}
	return out
}

// hasWriteHooks reports whether the Resource runs user code around writes
// (the case where a transaction is needed to keep hooks and write atomic).
func (c *ResourceConfig) hasWriteHooks() bool {
	if c == nil {
		return false
	}
	return c.BeforeWrite != nil || c.BeforeCreate != nil || c.BeforeUpdate != nil ||
		c.BeforeDelete != nil || c.AfterCreate != nil || c.AfterUpdate != nil ||
		c.AfterDelete != nil || c.OnMutate != nil
}

// resourceTransactor returns the repository as a Transactor when the
// convention applies (see ResourceConfig.NoTx), else nil.
func resourceTransactor(repo domain.ResourceRepository, c *ResourceConfig) domain.Transactor {
	if c == nil || c.NoTx || repo == nil {
		return nil
	}
	t, ok := repo.(domain.Transactor)
	if !ok {
		return nil
	}
	return t
}
