// Package audittest checks audit.Store implementations.
package audittest

import (
	"context"
	"slices"
	"testing"
	"time"

	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/audit"
)

// StoreSuite runs the contract of audit.Store; newStore returns an empty
// store per call.
func StoreSuite(t *testing.T, newStore func(t *testing.T) audit.Store) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s := newStore(t)
	e := func(min int, org, actor, service, action string) audit.Entry {
		return audit.Entry{ID: nitrouuid.NewString(), At: now.Add(time.Duration(min) * time.Minute), Service: service, ActorType: "account",
			ActorID: actor, ActorEmail: actor + "@x.test", OrgID: org, Action: action, Targets: []string{"t1", "t2"}, Status: 200, IP: "1.2.3.4", UserAgent: "ua", RequestID: "r"}
	}
	if err := s.Append(ctx, []audit.Entry{
		e(0, "o1", "a", "api", "POST /x"), e(1, "o1", "b", "api", "DELETE /x/{id}"), e(2, "o2", "a", "billing", "POST /y"), e(3, "", "a", "auth", "auth.login_failed"),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Query(ctx, audit.Query{})
	if err != nil || len(got) != 4 || got[0].Action != "auth.login_failed" || got[3].Action != "POST /x" {
		t.Fatalf("all = %+v, %v", got, err)
	}
	if !slices.Equal(got[3].Targets, []string{"t1", "t2"}) || got[3].ActorEmail != "a@x.test" || !got[3].At.Equal(now) || got[3].Status != 200 || got[3].IP != "1.2.3.4" {
		t.Fatalf("round trip = %+v", got[3])
	}
	for name, c := range map[string]struct {
		q    audit.Query
		want int
	}{
		"org":     {audit.Query{OrgID: "o1"}, 2},
		"actor":   {audit.Query{ActorID: "a"}, 3},
		"service": {audit.Query{Service: "billing"}, 1},
		"action":  {audit.Query{ActionPrefix: "auth."}, 1},
		"since":   {audit.Query{Since: now.Add(time.Minute)}, 3},
		"until":   {audit.Query{Until: now.Add(time.Minute)}, 1},
		"limit":   {audit.Query{Limit: 2}, 2},
		"none":    {audit.Query{OrgID: "o3"}, 0},
	} {
		got, err := s.Query(ctx, c.q)
		if err != nil || len(got) != c.want {
			t.Errorf("%s = %d, %v", name, len(got), err)
		}
	}
	if n, err := s.Prune(ctx, now.Add(2*time.Minute)); err != nil || n != 2 {
		t.Fatalf("Prune = %d, %v", n, err)
	}
	if got, _ := s.Query(ctx, audit.Query{}); len(got) != 2 {
		t.Fatalf("after prune = %d", len(got))
	}
}
