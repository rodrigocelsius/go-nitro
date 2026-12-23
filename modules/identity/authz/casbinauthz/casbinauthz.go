// Package casbinauthz decides authz permissions with Casbin.
//
//	e, _ := casbinauthz.NewEnforcer(adapter) // DefaultModel; nil adapter: in memory
//	e.AddPolicy("editor", "*", "posts", "write")
//	az := authz.MustNew(perms, roles, authz.WithEngine(casbinauthz.New(e)))
//
// Each check of "res.act" asks the enforcer (sub, dom, obj, act) once per
// role of the Subject and once for its id, with dom = the active tenant
// and obj = the resource ("posts"), so policies can grant to roles (as
// identity assigns them) or to single accounts, across tenants ("*") or in
// one. Bypass roles never reach the engine. Subjects built from explicit
// permissions (API keys, authz.PermissionSubject) keep exactly those.
package casbinauthz

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/casbin/casbin/v2/persist"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
)

// DefaultModel is RBAC with domains: policies are (sub, dom, obj, act);
// "*" as dom or act matches any, obj supports keyMatch ("posts", "posts/*"),
// and g(user, role, dom) groupings add role inheritance on top of the
// roles the Subject already carries.
const DefaultModel = `
[request_definition]
r = sub, dom, obj, act

[policy_definition]
p = sub, dom, obj, act

[role_definition]
g = _, _, _

[policy_effect]
e = some(where (p.eft == allow))

[matchers]
m = g(r.sub, p.sub, r.dom) && (p.dom == "*" || r.dom == p.dom) && keyMatch(r.obj, p.obj) && (p.act == "*" || r.act == p.act)
`

// NewEnforcer builds a synchronized enforcer for DefaultModel. A nil
// adapter keeps the policies in memory.
func NewEnforcer(adapter persist.Adapter) (*casbin.SyncedEnforcer, error) {
	m, err := model.NewModelFromString(DefaultModel)
	if err != nil {
		return nil, err
	}
	if adapter == nil {
		return casbin.NewSyncedEnforcer(m)
	}
	return casbin.NewSyncedEnforcer(m, adapter)
}

// Request builds the enforce request for one subject name (a role or the
// Subject id). The default is (name, tenant, resource, action).
type Request func(name string, s *authz.Subject, resource, action string, obj any) []any

// Option configures New.
type Option func(*Engine)

// WithRequest replaces the request, for models other than DefaultModel
// (e.g. an object id taken from obj for ABAC).
func WithRequest(r Request) Option { return func(e *Engine) { e.req = r } }

// WithoutSubjectID asks the enforcer for the roles only.
func WithoutSubjectID() Option { return func(e *Engine) { e.noID = true } }

// Engine is an authz.Engine over a Casbin enforcer.
type Engine struct {
	e    casbin.IEnforcer
	req  Request
	noID bool
}

var _ authz.Engine = (*Engine)(nil)

// New wraps an enforcer; use a synchronized one (NewEnforcer,
// casbin.NewSyncedEnforcer) when policies change at run time.
func New(e casbin.IEnforcer, opts ...Option) *Engine {
	if e == nil {
		panic("casbinauthz: nil enforcer")
	}
	en := &Engine{e: e, req: defaultRequest}
	for _, o := range opts {
		o(en)
	}
	return en
}

func defaultRequest(name string, s *authz.Subject, resource, action string, _ any) []any {
	return []any{name, s.TenantID, resource, action}
}

// Can implements authz.Engine.
func (e *Engine) Can(_ context.Context, s *authz.Subject, perm string, obj any) (bool, error) {
	if s == nil {
		return false, nil
	}
	if s.Scoped {
		return s.Can(perm), nil
	}
	resource, action, ok := split(perm)
	if !ok {
		return false, fmt.Errorf("casbinauthz: permission %q is not resource.action", perm)
	}
	names := s.Roles
	if !e.noID && s.ID != "" {
		names = append(slices.Clip(names), s.ID)
	}
	for _, name := range names {
		if name == "" {
			continue
		}
		ok, err := e.e.Enforce(e.req(name, s, resource, action, obj)...)
		if err != nil {
			return false, fmt.Errorf("casbinauthz: %w", err)
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

func split(perm string) (resource, action string, ok bool) {
	i := strings.LastIndexByte(perm, '.')
	if i <= 0 || i == len(perm)-1 {
		return "", "", false
	}
	return perm[:i], perm[i+1:], true
}

// Validate checks DefaultModel policies against the catalog: a policy
// naming an exact resource and action ("posts", "write") must be a
// declared permission. Patterns ("posts/*", "*") are not checked. Call it
// at boot after loading the policies, like authz.New does for roles.
func Validate(e casbin.IEnforcer, perms authz.Permissions) error {
	rules, err := e.GetPolicy()
	if err != nil {
		return fmt.Errorf("casbinauthz: %w", err)
	}
	for _, p := range rules {
		if len(p) < 4 {
			return fmt.Errorf("casbinauthz: policy %v is not (sub, dom, obj, act)", p)
		}
		obj, act := p[2], p[3]
		if strings.ContainsAny(obj, "*:{}()") || act == "*" {
			continue
		}
		if !perms.Has(obj + "." + act) {
			return fmt.Errorf("casbinauthz: policy %v grants undefined permission %q", p, obj+"."+act)
		}
	}
	return nil
}
