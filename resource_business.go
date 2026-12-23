package nitro

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/rodrigocelsius/go-nitro/core/v3/usecases"
)

// Page holds pagination from ?page= and ?per_page= (defaults 1 and 20).
type Page struct {
	Number  int
	PerPage int
}

// PageFrom reads pagination query params from the request context.
// Values are clamped like Resource List: page to 1..DefaultListMaxPage,
// per_page to 1..max(DefaultListMaxPerPage, defaultPerPage), so a client
// cannot ask for a negative offset or an unbounded result set.
func PageFrom(c *Ctx, defaultPerPage int) Page {
	return pageFrom(c, defaultPerPage, 0, 0)
}

// pageFrom is PageFrom with explicit caps (0 = framework default).
func pageFrom(c *Ctx, defaultPerPage, maxPerPage, maxPage int) Page {
	if defaultPerPage <= 0 {
		defaultPerPage = DefaultListPerPage
	}
	if maxPerPage <= 0 {
		maxPerPage = max(DefaultListMaxPerPage, defaultPerPage)
	}
	if maxPage <= 0 {
		maxPage = DefaultListMaxPage
	}
	p := Page{
		Number:  c.Int("page", 1),
		PerPage: c.Int("per_page", defaultPerPage),
	}
	p.Number = min(max(p.Number, 1), maxPage)
	if p.PerPage < 1 {
		p.PerPage = defaultPerPage
	}
	p.PerPage = min(p.PerPage, maxPerPage)
	return p
}

// DefaultListPerPage is the default page size for PageFrom and Resource list.
const DefaultListPerPage = 20

// Pagination caps shared by PageFrom and Resource list (anti-DoS).
const (
	DefaultListMaxPerPage = usecases.DefaultListMaxPerPage
	DefaultListMaxPage    = usecases.DefaultListMaxPage
)

// ResourceRule validates an entity before a resource Command runs.
type ResourceRule struct {
	err error
	fn  reflect.Value
}

// ResourceCommand is a business action on a Resource (item or collection).
type ResourceCommand struct {
	Name  string
	err   error
	fn    reflect.Value
	roles []string
	when  reflect.Value // func(*T) bool or func(T) bool
}

// ResourceQuery is a named read-only route under /queries/{name}.
type ResourceQuery struct {
	Name string
	err  error
	fn   reflect.Value
}

// Rules builds global rules for ResourceConfig (evaluated before item Commands).
func Rules[T any](fns ...func(*T) error) []ResourceRule {
	out := make([]ResourceRule, 0, len(fns))
	for _, fn := range fns {
		if fn == nil {
			out = append(out, ResourceRule{err: errors.New("Rules: nil function")})
			continue
		}
		out = append(out, ResourceRule{fn: reflect.ValueOf(fn)})
	}
	return out
}

// Cmd registers a business Command. Name becomes the URL segment.
//
// Item (POST /:id/{name}): func(ctx, id string) (T, error) or func(ctx, id, in Input) (T, error).
// Collection (POST /{name}): func(ctx, in Input) (T, error) or func(ctx) (T, error).
func Cmd(name string, fn any) ResourceCommand {
	v, err := businessFunc("Cmd", name, fn)
	if err != nil {
		return ResourceCommand{Name: name, err: err}
	}
	return ResourceCommand{Name: name, fn: v}
}

// Commands builds a Command slice for ResourceConfig.
func Commands(cmds ...ResourceCommand) []ResourceCommand {
	return append([]ResourceCommand(nil), cmds...)
}

// Roles requires JWT roles when the Command runs (use with JWTMiddleware).
func (c ResourceCommand) Roles(roles ...string) ResourceCommand {
	c.roles = append([]string(nil), roles...)
	return c
}

// When applies Roles only when the predicate is true on the loaded entity.
func (c ResourceCommand) When(fn any) ResourceCommand {
	v := reflect.ValueOf(fn)
	if v.Kind() != reflect.Func || v.IsNil() || v.Type().NumIn() != 1 || v.Type().NumOut() != 1 || v.Type().Out(0).Kind() != reflect.Bool {
		c.err = fmt.Errorf("Cmd(%q).When: want func(*T) bool, got %T", c.Name, fn)
		return c
	}
	c.when = v
	return c
}

// Q registers a named query (GET /queries/{name}).
//
//	func(ctx context.Context, page Page) (any, error)
func Q(name string, fn any) ResourceQuery {
	v, err := businessFunc("Q", name, fn)
	if err != nil {
		return ResourceQuery{Name: name, err: err}
	}
	return ResourceQuery{Name: name, fn: v}
}

// Queries builds a Query slice for ResourceConfig.
func Queries(qs ...ResourceQuery) []ResourceQuery {
	return append([]ResourceQuery(nil), qs...)
}

// businessFunc checks what Cmd and Q were given. Mistakes are reported by
// Resource as configuration errors (app.Err / Listen), never as a panic.
func businessFunc(kind, name string, fn any) (reflect.Value, error) {
	if name == "" {
		return reflect.Value{}, fmt.Errorf("%s: empty name", kind)
	}
	v := reflect.ValueOf(fn)
	if v.Kind() != reflect.Func || v.IsNil() {
		return reflect.Value{}, fmt.Errorf("%s(%q): want a function, got %T", kind, name, fn)
	}
	return v, nil
}
