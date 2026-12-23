package domain

import (
	"context"
	"testing"
)

type fakeTenantCtx struct {
	context.Context
	id string
}

func (f fakeTenantCtx) TenantID() string { return f.id }

func TestTenantFrom(t *testing.T) {
	if got := TenantFrom(context.Background()); got != "" {
		t.Fatalf("empty ctx: got %q", got)
	}
	ctx := WithTenant(context.Background(), "t1")
	if got := TenantFrom(context.WithValue(ctx, struct{}{}, 1)); got != "t1" {
		t.Fatalf("WithTenant through a wrapper: got %q", got)
	}
	if got := TenantFrom(WithRequest(context.Background(), &Ctx{AdapterData: fakeTenantCtx{context.Background(), "t2"}})); got != "t2" {
		t.Fatalf("WithRequest: got %q", got)
	}
	if got := TenantFrom(fakeTenantCtx{context.Background(), "t3"}); got != "t3" {
		t.Fatalf("request as ctx: got %q", got)
	}
	if got := TenantFrom(WithTenant(fakeTenantCtx{context.Background(), "t3"}, "t4")); got != "t4" {
		t.Fatalf("WithTenant wins: got %q", got)
	}
	if got := TenantFrom(nil); got != "" { //nolint:staticcheck // nil ctx is tolerated
		t.Fatalf("nil ctx: got %q", got)
	}
}
