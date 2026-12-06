package authz

import (
	"context"
	"fmt"
	"reflect"
	"strings"
)

type policyKey struct {
	t    reflect.Type
	perm string
}

// Policy registers a per-record rule for T on perms (exact permissions).
// When a check names one of perms with a *T (or T), the policy decides,
// so it may combine roles with ownership:
//
//	authz.Policy(az, []string{"products.update", "products.delete"},
//	    func(ctx context.Context, s *authz.Subject, p *Product) bool {
//	        return s.Can("products.update") && (p.OwnerID == s.ID || s.HasRole("manager"))
//	    })
//
// It panics on an undeclared or wildcard permission (a boot-time mistake).
func Policy[T any](az *Authorizer, perms []string, fn func(ctx context.Context, s *Subject, obj *T) bool) {
	if fn == nil || len(perms) == 0 {
		panic("authz: Policy needs permissions and a function")
	}
	t := reflect.TypeFor[*T]()
	wrapped := func(ctx context.Context, s *Subject, obj any) bool {
		switch v := obj.(type) {
		case *T:
			return v != nil && fn(ctx, s, v)
		case T:
			return fn(ctx, s, &v)
		}
		return false
	}
	az.polMu.Lock()
	defer az.polMu.Unlock()
	for _, p := range perms {
		if _, act, ok := strings.Cut(p, "."); !ok || act == Wildcard || !az.perms.Has(p) {
			panic(fmt.Sprintf("authz: Policy on undeclared permission %q", p))
		}
		az.policies[policyKey{t, p}] = wrapped
	}
}

// policy finds the rule for obj's type (T and *T share it).
func (a *Authorizer) policy(t reflect.Type, perm string) func(context.Context, *Subject, any) bool {
	if t.Kind() != reflect.Pointer {
		t = reflect.PointerTo(t)
	}
	a.polMu.RLock()
	defer a.polMu.RUnlock()
	return a.policies[policyKey{t, perm}]
}
