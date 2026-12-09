package authz

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"

	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
)

// Error is an authorization failure with a stable Code; it implements
// nitro's HTTPError.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string   { return e.Message }
func (e *Error) StatusCode() int { return e.Status }
func (e *Error) Body() any       { return map[string]string{"error": e.Message, "code": e.Code} }

// Is matches any *Error with the same Code.
func (e *Error) Is(target error) bool {
	var t *Error
	return errors.As(target, &t) && t.Code == e.Code
}

var (
	ErrUnauthenticated = &Error{http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required"}
	ErrForbidden       = &Error{http.StatusForbidden, "FORBIDDEN", "you do not have permission to do this"}
	ErrMFARequired     = &Error{http.StatusForbidden, "MFA_REQUIRED", "this action requires two-factor authentication"}
)

var errNotInstalled = errors.New("authz: no Authorizer on the request (app.Use(az.Middleware()) or authz.SetDefault(az))")

const (
	authorizerLocal = "authz.authorizer"
	subjectLocal    = "authz.subject"
)

var defaultAz atomic.Pointer[Authorizer]

// SetDefault makes az the Authorizer of requests that carry none.
func SetDefault(az *Authorizer) { defaultAz.Store(az) }

// Middleware puts az on every request; the package-level checks (Can,
// ResourceGuard, Authorize, From) use it.
func (a *Authorizer) Middleware() nitro.Handler {
	return func(c *nitro.Ctx) error {
		Attach(c, a)
		return nil
	}
}

// Attach puts az on the request (identity.WithAuthorizer does it).
func Attach(c *nitro.Ctx, az *Authorizer) { c.Set(authorizerLocal, az) }

// Of returns the Authorizer of the request (or the default).
func Of(c *nitro.Ctx) *Authorizer {
	if az, ok := c.Get(authorizerLocal).(*Authorizer); ok {
		return az
	}
	return defaultAz.Load()
}

// From returns the Subject of the request, built once from c.Claims() and
// the "amr" local. ErrUnauthenticated when the request has no claims.
func From(c *nitro.Ctx) (*Subject, error) {
	if s, ok := c.Get(subjectLocal).(*Subject); ok {
		return s, nil
	}
	az := Of(c)
	if az == nil {
		return nil, errNotInstalled
	}
	claims, err := c.Claims()
	if err != nil || claims.UserID == "" {
		return nil, ErrUnauthenticated
	}
	amr, _ := c.Get("amr").([]string)
	s := az.Subject(claims.UserID, claims.Email, claims.TenantID, claims.Roles, amr)
	c.Set(subjectLocal, s)
	return s, nil
}

// Set makes s the Subject of the request: From returns it instead of
// building one from the claims (API keys, service credentials).
func Set(c *nitro.Ctx, s *Subject) { c.Set(subjectLocal, s) }

type subjectKey struct{}

// WithSubject stores s in ctx, for checks outside a request (jobs, tests).
func WithSubject(ctx context.Context, s *Subject) context.Context {
	return context.WithValue(ctx, subjectKey{}, s)
}

// FromContext returns the Subject of ctx: one stored with WithSubject, or
// the request's (Resource hooks receive the request context).
func FromContext(ctx context.Context) (*Subject, error) {
	if s, ok := ctx.Value(subjectKey{}).(*Subject); ok && s != nil {
		return s, nil
	}
	if c, ok := nitro.RequestFrom(ctx); ok {
		return From(c)
	}
	return nil, ErrUnauthenticated
}

// Authorize returns nil when the request's subject may perm on obj (a
// policy for obj's type decides when registered), ErrForbidden otherwise.
func Authorize(c *nitro.Ctx, perm string, obj any) error {
	s, err := From(c)
	if err != nil {
		return err
	}
	return decide(c.Context(), s, perm, obj)
}

// AuthorizeContext is Authorize from a context (Resource BeforeUpdate,
// BeforeDelete, services).
func AuthorizeContext(ctx context.Context, perm string, obj any) error {
	s, err := FromContext(ctx)
	if err != nil {
		return err
	}
	return decide(ctx, s, perm, obj)
}

func decide(ctx context.Context, s *Subject, perm string, obj any) error {
	if s.az == nil {
		return errNotInstalled
	}
	ok, err := s.az.Allowed(ctx, s, perm, obj)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func mustPerms(perms []string) {
	if len(perms) == 0 {
		panic("authz: no permission given")
	}
	for _, p := range perms {
		if p == Wildcard {
			continue
		}
		res, act, ok := strings.Cut(p, ".")
		if !ok || !nameRE.MatchString(res) || (act != Wildcard && !nameRE.MatchString(act)) {
			panic("authz: malformed permission " + p)
		}
	}
}

// Can requires every request to hold perm.
func Can(perm string) nitro.Handler { return CanAll(perm) }

// CanAll requires every one of perms.
func CanAll(perms ...string) nitro.Handler {
	mustPerms(perms)
	return func(c *nitro.Ctx) error {
		s, err := From(c)
		if err != nil {
			return err
		}
		for _, p := range perms {
			if err := decide(c.Context(), s, p, nil); err != nil {
				return err
			}
		}
		return nil
	}
}

// CanAny requires at least one of perms.
func CanAny(perms ...string) nitro.Handler {
	mustPerms(perms)
	return func(c *nitro.Ctx) error {
		s, err := From(c)
		if err != nil {
			return err
		}
		for _, p := range perms {
			err = decide(c.Context(), s, p, nil)
			if err == nil {
				return nil
			}
			if !errors.Is(err, ErrForbidden) {
				return err
			}
		}
		return ErrForbidden
	}
}

// RequireMFA requires a session that passed a second factor.
func RequireMFA() nitro.Handler {
	return func(c *nitro.Ctx) error {
		s, err := From(c)
		if err != nil {
			return err
		}
		if !s.MFA() && !s.Bypass() {
			return ErrMFARequired
		}
		return nil
	}
}

// ResourceGuard checks "<resource>.<action>" on the routes of a Resource:
// GET/HEAD → read, POST → create, PUT/PATCH → update, DELETE → delete, and
// Commands POST /:id/<cmd> and POST /<cmd> → "<resource>.<cmd>". Declare
// each command as an action of the resource: a collection command that is
// not declared is checked as create.
//
//	app.Resource(&Product{}, repo, nitro.ResourceConfig{
//	    Middleware: []nitro.Handler{authz.ResourceGuard("products")},
//	})
func ResourceGuard(resource string) nitro.Handler {
	if !nameRE.MatchString(resource) {
		panic("authz: invalid resource name " + resource)
	}
	return func(c *nitro.Ctx) error {
		s, err := From(c)
		if err != nil {
			return err
		}
		act := action(c, s.az, resource)
		if act == "" {
			return ErrForbidden
		}
		return decide(c.Context(), s, resource+"."+act, nil)
	}
}

func action(c *nitro.Ctx, az *Authorizer, resource string) string {
	switch c.Method() {
	case http.MethodGet, http.MethodHead:
		return "read"
	case http.MethodPut, http.MethodPatch:
		return "update"
	case http.MethodDelete:
		return "delete"
	case http.MethodPost:
		path := strings.TrimRight(c.Path(), "/")
		last := path[strings.LastIndexByte(path, '/')+1:]
		if id := c.Param("id"); id != "" && last != id {
			return last // item command
		}
		switch last {
		case "read", "create", "update", "delete":
		default:
			if az != nil && az.perms.res[resource][last] {
				return last // collection command
			}
		}
		return "create"
	}
	return ""
}
