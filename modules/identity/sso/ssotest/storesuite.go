// Package ssotest checks sso.Store implementations.
package ssotest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/sso"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
)

// StoreSuite runs the contract of sso.Store; newStore returns an empty
// store per call.
func StoreSuite(t *testing.T, newStore func(t *testing.T) sso.Store) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := now.Add(time.Minute)

	t.Run("Connections", func(t *testing.T) {
		s := newStore(t)
		org1, org2 := nitrouuid.NewString(), nitrouuid.NewString()
		if _, err := s.Connection(ctx, org1); !errors.Is(err, sso.ErrNotEnabled) {
			t.Fatalf("missing = %v", err)
		}
		c := &sso.Connection{OrgID: org1, IdPEntityID: "https://idp/1", IdPSSOURL: "https://idp/sso", IdPCertificate: "PEM", DefaultRole: "viewer",
			Enforce: true, Domains: []sso.Domain{{Name: "a.test", Token: "t1", VerifiedAt: &at}, {Name: "b.test", Token: "t2"}}, CreatedAt: now, UpdatedAt: now}
		if err := s.SaveConnection(ctx, c); err != nil {
			t.Fatal(err)
		}
		got, err := s.Connection(ctx, org1)
		if err != nil || got.IdPEntityID != "https://idp/1" || !got.Enforce || len(got.Domains) != 2 || got.Domains[0].VerifiedAt == nil ||
			!got.Domains[0].VerifiedAt.Equal(at) || got.Domains[1].VerifiedAt != nil || got.Domains[1].Token != "t2" || !got.CreatedAt.Equal(now) {
			t.Fatalf("Connection = %+v, %v", got, err)
		}
		if got, err := s.ConnectionByDomain(ctx, "a.test"); err != nil || got.OrgID != org1 {
			t.Fatalf("ConnectionByDomain = %+v, %v", got, err)
		}
		if _, err := s.ConnectionByDomain(ctx, "b.test"); !errors.Is(err, sso.ErrNotEnabled) {
			t.Fatalf("unverified domain = %v", err)
		}
		// Another organization may list a domain, not hold it verified.
		c2 := &sso.Connection{OrgID: org2, IdPEntityID: "https://idp/2", IdPSSOURL: "https://idp/sso", IdPCertificate: "PEM", DefaultRole: "viewer",
			Domains: []sso.Domain{{Name: "a.test", Token: "t3"}, {Name: "b.test", Token: "t4", VerifiedAt: &at}}, CreatedAt: now, UpdatedAt: now}
		if err := s.SaveConnection(ctx, c2); err != nil {
			t.Fatal(err)
		}
		c2.Domains[0].VerifiedAt = &at
		if err := s.SaveConnection(ctx, c2); !errors.Is(err, sso.ErrDomainTaken) {
			t.Fatalf("taking a verified domain = %v", err)
		}
		if got, _ := s.ConnectionByDomain(ctx, "b.test"); got == nil || got.OrgID != org2 {
			t.Fatalf("b.test = %+v", got)
		}
		// Replacing keeps one row per organization.
		c.Domains = c.Domains[:1]
		c.Enforce = false
		if err := s.SaveConnection(ctx, c); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Connection(ctx, org1); len(got.Domains) != 1 || got.Enforce {
			t.Fatalf("after replace = %+v", got)
		}
		if err := s.DeleteConnection(ctx, org1); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ConnectionByDomain(ctx, "a.test"); !errors.Is(err, sso.ErrNotEnabled) {
			t.Fatalf("after delete = %v", err)
		}
		c2.Domains[0].VerifiedAt = &at
		if err := s.SaveConnection(ctx, c2); err != nil {
			t.Fatalf("a freed domain = %v", err)
		}
	})

	t.Run("Assertions", func(t *testing.T) {
		s := newStore(t)
		if ok, err := s.UseAssertion(ctx, "_a1", now.Add(time.Minute)); err != nil || !ok {
			t.Fatalf("first use = %v, %v", ok, err)
		}
		if ok, err := s.UseAssertion(ctx, "_a1", now.Add(time.Minute)); err != nil || ok {
			t.Fatalf("second use = %v, %v", ok, err)
		}
		_, _ = s.UseAssertion(ctx, "_a2", now.Add(time.Hour))
		if n, err := s.PruneAssertions(ctx, now.Add(2*time.Minute)); err != nil || n != 1 {
			t.Fatalf("PruneAssertions = %d, %v", n, err)
		}
		if ok, _ := s.UseAssertion(ctx, "_a2", now.Add(time.Hour)); ok {
			t.Fatal("a live id was pruned")
		}
	})
}
