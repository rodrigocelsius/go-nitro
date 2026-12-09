// Package authz is role-based authorization with permissions, wildcards,
// per-record policies and a pluggable decision engine. It reads the subject
// from the request claims (c.Claims()), so it works with identity, with
// nitro.JWTMiddleware or any middleware that fills the same values.
//
//	var Perms = authz.Define(
//	    authz.Resource("products", "read", "create", "update", "delete", "publish"),
//	    authz.Resource("orders", "read", "refund"),
//	)
//	var Roles = authz.Roles{
//	    "admin":   {"*"},
//	    "manager": {"products.*", "orders.read"},
//	    "seller":  {"products.read"},
//	}
//	az := authz.MustNew(Perms, Roles, authz.BypassRoles("super_admin"))
//	app.Use(az.Middleware())
//	api.Post("/products/:id/publish", h.Publish, authz.Can("products.publish"))
package authz

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Wildcard grants every permission; "<resource>.*" grants every action of
// a resource.
const Wildcard = "*"

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// ResourceDef declares the actions of one resource.
type ResourceDef struct {
	Name    string
	Actions []string
}

// Resource declares a resource and its actions: permission "<name>.<action>".
func Resource(name string, actions ...string) ResourceDef {
	return ResourceDef{Name: name, Actions: actions}
}

// Permissions is the catalog of permissions the app declares.
type Permissions struct {
	res  map[string]map[string]bool
	errs []error
}

// Define builds the permission catalog. Invalid names surface as an error
// from New.
func Define(defs ...ResourceDef) Permissions {
	p := Permissions{res: map[string]map[string]bool{}}
	for _, d := range defs {
		if !nameRE.MatchString(d.Name) {
			p.errs = append(p.errs, fmt.Errorf("authz: invalid resource name %q", d.Name))
			continue
		}
		if len(d.Actions) == 0 {
			p.errs = append(p.errs, fmt.Errorf("authz: resource %q has no actions", d.Name))
		}
		acts := p.res[d.Name]
		if acts == nil {
			acts = map[string]bool{}
			p.res[d.Name] = acts
		}
		for _, a := range d.Actions {
			if !nameRE.MatchString(a) {
				p.errs = append(p.errs, fmt.Errorf("authz: invalid action %q of %q", a, d.Name))
				continue
			}
			acts[a] = true
		}
	}
	return p
}

// Has reports whether perm is declared ("res.action"), or is a valid
// wildcard ("res.*" of a declared resource, or "*").
func (p Permissions) Has(perm string) bool {
	if perm == Wildcard {
		return true
	}
	res, act, ok := strings.Cut(perm, ".")
	if !ok {
		return false
	}
	acts, ok := p.res[res]
	if !ok {
		return false
	}
	return act == Wildcard || acts[act]
}

// Actions returns the declared actions of resource, sorted.
func (p Permissions) Actions(resource string) []string {
	out := make([]string, 0, len(p.res[resource]))
	for a := range p.res[resource] {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// All returns every declared permission, sorted.
func (p Permissions) All() []string {
	var out []string
	for r, acts := range p.res {
		for a := range acts {
			out = append(out, r+"."+a)
		}
	}
	sort.Strings(out)
	return out
}

// Roles maps a role to the permissions it grants (wildcards allowed).
type Roles map[string][]string

// Engine replaces the built-in decision (roles, then policies), e.g. with
// Casbin, OpenFGA or Cerbos. Bypass roles are still honored before it.
type Engine interface {
	Can(ctx context.Context, s *Subject, perm string, obj any) (bool, error)
}

// Option configures New.
type Option func(*Authorizer)

// BypassRoles grants everything to these roles, policies included (like
// nitro.WithBypassRoles). They need not appear in Roles.
func BypassRoles(roles ...string) Option {
	return func(a *Authorizer) {
		for _, r := range roles {
			a.bypass[r] = true
		}
	}
}

// MFARoles marks roles that only count in a session authenticated with a
// second factor (identity drops them from other sessions).
func MFARoles(roles ...string) Option {
	return func(a *Authorizer) {
		for _, r := range roles {
			a.mfa[r] = true
		}
	}
}

// WithEngine delegates decisions to an external engine.
func WithEngine(e Engine) Option { return func(a *Authorizer) { a.engine = e } }

// Authorizer decides what a Subject may do.
type Authorizer struct {
	perms    Permissions
	bypass   map[string]bool
	mfa      map[string]bool
	engine   Engine
	mu       sync.RWMutex
	roles    Roles
	cache    sync.Map // role-set key → *grants
	cacheN   atomic.Int64
	polMu    sync.RWMutex
	policies map[policyKey]func(context.Context, *Subject, any) bool
}

// maxCached bounds the grants cache (distinct role combinations).
const maxCached = 10_000

// New validates the roles against the catalog: a role granting an unknown
// permission is an error at boot, not a silent deny at run time.
func New(perms Permissions, roles Roles, opts ...Option) (*Authorizer, error) {
	a := &Authorizer{perms: perms, bypass: map[string]bool{}, mfa: map[string]bool{},
		policies: map[policyKey]func(context.Context, *Subject, any) bool{}}
	for _, o := range opts {
		o(a)
	}
	if perms.res == nil {
		return nil, errors.New("authz: permissions not defined (use authz.Define)")
	}
	errs := append([]error(nil), perms.errs...)
	if err := a.check(roles); err != nil {
		errs = append(errs, err)
	}
	for r := range a.mfa {
		if _, ok := roles[r]; !ok && !a.bypass[r] {
			errs = append(errs, fmt.Errorf("authz: MFA role %q is not defined", r))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	a.roles = cloneRoles(roles)
	return a, nil
}

// MustNew is New that panics, for package-level declarations.
func MustNew(perms Permissions, roles Roles, opts ...Option) *Authorizer {
	a, err := New(perms, roles, opts...)
	if err != nil {
		panic(err)
	}
	return a
}

func (a *Authorizer) check(roles Roles) error {
	var errs []error
	for role, grants := range roles {
		if !nameRE.MatchString(role) {
			errs = append(errs, fmt.Errorf("authz: invalid role name %q", role))
		}
		for _, g := range grants {
			if !a.perms.Has(g) {
				errs = append(errs, fmt.Errorf("authz: role %q grants unknown permission %q", role, g))
			}
		}
	}
	return errors.Join(errs...)
}

// SetRoles replaces the role definitions at run time (e.g. roles edited by
// customers and loaded from the database), validated like New.
func (a *Authorizer) SetRoles(roles Roles) error {
	if err := a.check(roles); err != nil {
		return err
	}
	a.mu.Lock()
	a.roles = cloneRoles(roles)
	a.cache.Clear()
	a.cacheN.Store(0)
	a.mu.Unlock()
	return nil
}

func cloneRoles(r Roles) Roles {
	out := make(Roles, len(r))
	for k, v := range r {
		out[k] = slices.Clone(v)
	}
	return out
}

// Permissions returns the catalog.
func (a *Authorizer) Permissions() Permissions { return a.perms }

// HasRole reports whether role is defined (bypass roles included).
func (a *Authorizer) HasRole(role string) bool {
	if a.bypass[role] {
		return true
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	_, ok := a.roles[role]
	return ok
}

// RoleNames returns the defined roles, sorted (bypass roles included).
func (a *Authorizer) RoleNames() []string {
	a.mu.RLock()
	out := make([]string, 0, len(a.roles)+len(a.bypass))
	for r := range a.roles {
		out = append(out, r)
	}
	a.mu.RUnlock()
	for r := range a.bypass {
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out
}

// RequiresMFA reports whether role only counts in a second-factor session.
func (a *Authorizer) RequiresMFA(role string) bool { return a.mfa[role] }

// IsBypass reports whether role is a bypass role.
func (a *Authorizer) IsBypass(role string) bool { return a.bypass[role] }

// Grants returns the permissions role grants as declared (wildcards kept).
func (a *Authorizer) Grants(role string) []string {
	if a.bypass[role] {
		return []string{Wildcard}
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return slices.Clone(a.roles[role])
}

// grants is the resolved permission set of one role combination.
type grants struct {
	bypass bool
	all    bool
	res    map[string]bool // resource → every action
	exact  map[string]bool
}

func (g *grants) can(perm string) bool {
	if g.bypass || g.all {
		return true
	}
	if perm == Wildcard {
		return false
	}
	res, act, _ := strings.Cut(perm, ".")
	if g.res[res] {
		return true
	}
	return act != Wildcard && g.exact[perm]
}

func roleKey(roles []string) string {
	s := slices.Clone(roles)
	sort.Strings(s)
	return strings.Join(slices.Compact(s), "\x00")
}

func (g *grants) add(p string) {
	switch res, act, _ := strings.Cut(p, "."); {
	case p == Wildcard:
		g.all = true
	case act == Wildcard:
		g.res[res] = true
	default:
		g.exact[p] = true
	}
}

func (a *Authorizer) resolve(roles []string) *grants {
	key := roleKey(roles)
	if g, ok := a.cache.Load(key); ok {
		return g.(*grants)
	}
	g := &grants{res: map[string]bool{}, exact: map[string]bool{}}
	a.mu.RLock()
	for _, r := range roles {
		if a.bypass[r] {
			g.bypass = true
		}
		for _, p := range a.roles[r] {
			g.add(p)
		}
	}
	a.mu.RUnlock()
	if a.cacheN.Add(1) > maxCached {
		a.cache.Clear()
		a.cacheN.Store(1)
	}
	a.cache.Store(key, g)
	return g
}

// Subject is who is acting: identity, active tenant and roles, with the
// effective permissions resolved (and cached) by the Authorizer.
type Subject struct {
	ID       string
	Email    string
	TenantID string
	Roles    []string
	// AMR lists the authentication methods of the session ("pwd", "otp", …).
	AMR []string
	// Scoped marks a Subject built by PermissionSubject: its permissions
	// are its own, not its roles'.
	Scoped bool

	az *Authorizer
	g  *grants
}

// Subject builds a Subject; its permissions come from roles.
func (a *Authorizer) Subject(id, email, tenantID string, roles, amr []string) *Subject {
	return &Subject{ID: id, Email: email, TenantID: tenantID, Roles: slices.Clone(roles), AMR: slices.Clone(amr), az: a, g: a.resolve(roles)}
}

// PermissionSubject builds a Subject that holds exactly perms and no role
// (an API key, a service): undefined permissions are ignored and "*" is
// not granted.
func (a *Authorizer) PermissionSubject(id, tenantID string, perms []string) *Subject {
	g := &grants{res: map[string]bool{}, exact: map[string]bool{}}
	for _, p := range perms {
		if p != Wildcard && a.perms.Has(p) {
			g.add(p)
		}
	}
	return &Subject{ID: id, TenantID: tenantID, Scoped: true, az: a, g: g}
}

// Can reports whether the role permissions cover perm. "res.*" and "*"
// ask for the wildcard itself (e.g. CanAny("billing.read", "admin.*")).
func (s *Subject) Can(perm string) bool { return s != nil && s.g != nil && s.g.can(perm) }

// CanAny reports whether s has at least one of perms.
func (s *Subject) CanAny(perms ...string) bool {
	return slices.ContainsFunc(perms, s.Can)
}

// CanAll reports whether s has every one of perms.
func (s *Subject) CanAll(perms ...string) bool {
	for _, p := range perms {
		if !s.Can(p) {
			return false
		}
	}
	return len(perms) > 0
}

// HasRole reports whether s has role.
func (s *Subject) HasRole(role string) bool { return s != nil && slices.Contains(s.Roles, role) }

// Bypass reports whether s has a bypass role.
func (s *Subject) Bypass() bool { return s != nil && s.g != nil && s.g.bypass }

// MFA reports whether the session passed a second factor (RFC 8176 values).
func (s *Subject) MFA() bool { return s != nil && MFA(s.AMR) }

// MFA reports whether amr (RFC 8176 authentication methods) includes a
// second factor.
func MFA(amr []string) bool {
	for _, m := range amr {
		switch m {
		case "mfa", "otp", "totp", "hwk", "swk", "webauthn", "passkey":
			return true
		}
	}
	return false
}

// Permissions lists the declared permissions s holds, expanded and sorted.
func (s *Subject) Permissions() []string {
	if s == nil || s.az == nil {
		return nil
	}
	var out []string
	for _, p := range s.az.perms.All() {
		if s.Can(p) {
			out = append(out, p)
		}
	}
	return out
}

// Allowed is the full decision for perm on obj (obj may be nil): bypass
// roles pass; then the Engine, when set, decides; otherwise a policy
// registered for obj's type and perm decides; otherwise the roles do.
func (a *Authorizer) Allowed(ctx context.Context, s *Subject, perm string, obj any) (bool, error) {
	if s == nil {
		return false, ErrUnauthenticated
	}
	if !a.perms.Has(perm) {
		return false, fmt.Errorf("authz: permission %q is not defined", perm)
	}
	if s.Bypass() {
		return true, nil
	}
	if a.engine != nil {
		return a.engine.Can(ctx, s, perm, obj)
	}
	if obj != nil {
		if fn := a.policy(reflect.TypeOf(obj), perm); fn != nil {
			return fn(ctx, s, obj), nil
		}
	}
	return s.Can(perm), nil
}

// Covers reports whether s may hand out role: s must hold every permission
// the role grants (no privilege escalation); bypass roles need a bypass
// subject.
func (a *Authorizer) Covers(s *Subject, role string) bool {
	if s.Bypass() {
		return true
	}
	if a.bypass[role] || !a.HasRole(role) {
		return false
	}
	for _, p := range a.Grants(role) {
		if !s.Can(p) {
			return false
		}
	}
	return true
}
