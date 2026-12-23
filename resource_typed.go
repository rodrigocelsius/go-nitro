package nitro

import (
	"context"
	"fmt"
)

// On adapts a typed hook to the ResourceConfig hooks that receive the entity
// (BeforeWrite, BeforeCreate, BeforeUpdate, AfterCreate, AfterUpdate), so the
// hook needs no type assertion:
//
//	BeforeWrite: nitro.On(func(ctx context.Context, p *Product) error {
//	    p.Slug = nitro.Slugify(p.Name)
//	    return nil
//	}),
func On[T any](fn func(ctx context.Context, entity *T) error) func(context.Context, any) error {
	return func(ctx context.Context, entity any) error {
		e, ok := entity.(*T)
		if !ok || e == nil {
			return InternalError(fmt.Errorf("nitro: hook expects %T, the Resource passed %T", e, entity))
		}
		return fn(ctx, e)
	}
}

// OnSaved adapts a typed callback to ResourceConfig.AfterCommit: it runs after
// a create or update is committed (action is ActionCreate or ActionUpdate) and
// skips deletes, which carry only the id.
//
//	AfterCommit: nitro.OnSaved(func(ctx context.Context, action string, o *Order) {
//	    _ = nitro.Publish(ctx, q, "order."+action, o)
//	}),
func OnSaved[T any](fn func(ctx context.Context, action string, entity *T)) func(context.Context, string, any) {
	return func(ctx context.Context, action string, entityOrID any) {
		if action == ActionDelete {
			return
		}
		if e, ok := entityOf[T](entityOrID); ok {
			fn(ctx, action, e)
		}
	}
}

// Owner adapts a typed ownership check to ResourceConfig.OwnerCheck. An entity
// of another type is denied.
//
//	OwnerCheck: nitro.Owner(func(c *nitro.Ctx, o *Order) bool { return o.UserID == c.UserID() }),
func Owner[T any](fn func(c *Ctx, entity *T) bool) func(*Ctx, any) bool {
	return func(c *Ctx, entity any) bool {
		e, ok := entityOf[T](entity)
		return ok && fn(c, e)
	}
}

// entityOf accepts the entity by pointer or by value (repositories may return
// either); only for readers, a change to a value copy would be lost.
func entityOf[T any](v any) (*T, bool) {
	switch e := v.(type) {
	case *T:
		return e, e != nil
	case T:
		return &e, true
	}
	return nil, false
}
