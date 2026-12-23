// Package scimtest checks scim.Store implementations.
package scimtest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/scim"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
)

// StoreSuite runs the contract of scim.Store; newStore returns an empty
// store per call.
func StoreSuite(t *testing.T, newStore func(t *testing.T) scim.Store) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	org1, org2 := nitrouuid.NewString(), nitrouuid.NewString()

	t.Run("Config", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Config(ctx, org1); !errors.Is(err, scim.ErrNotEnabled) {
			t.Fatalf("missing config = %v", err)
		}
		c := &scim.Config{OrgID: org1, DefaultRole: "viewer", GroupRoles: map[string]string{"Eng": "developer", "Ops": "admin"}, CreatedAt: now, UpdatedAt: now}
		if err := s.SaveConfig(ctx, c); err != nil {
			t.Fatal(err)
		}
		c.TokenHash, c.TokenHint = "h1", "abcd"
		if err := s.SaveConfig(ctx, c); err != nil {
			t.Fatal(err)
		}
		got, err := s.ConfigByToken(ctx, "h1")
		if err != nil || got.OrgID != org1 || got.GroupRoles["Ops"] != "admin" || got.TokenHint != "abcd" || !got.CreatedAt.Equal(now) || got.LastUsedAt != nil {
			t.Fatalf("ConfigByToken = %+v, %v", got, err)
		}
		if _, err := s.ConfigByToken(ctx, "nope"); !errors.Is(err, scim.ErrNotFound) {
			t.Fatalf("unknown token = %v", err)
		}
		if _, err := s.ConfigByToken(ctx, ""); !errors.Is(err, scim.ErrNotFound) {
			t.Fatalf("empty token = %v", err)
		}
		if err := s.TouchConfig(ctx, org1, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Config(ctx, org1); got.LastUsedAt == nil || !got.LastUsedAt.Equal(now.Add(time.Minute)) {
			t.Fatalf("after touch = %+v", got)
		}
		_ = s.SaveConfig(ctx, &scim.Config{OrgID: org2, DefaultRole: "viewer", GroupRoles: map[string]string{}, CreatedAt: now, UpdatedAt: now})
		_ = s.SaveResource(ctx, &scim.Resource{ID: nitrouuid.NewString(), OrgID: org1, Kind: scim.KindUser, Name: "a@x.test", Data: []byte(`{}`), CreatedAt: now, UpdatedAt: now})
		_ = s.SaveResource(ctx, &scim.Resource{ID: nitrouuid.NewString(), OrgID: org2, Kind: scim.KindUser, Name: "a@x.test", Data: []byte(`{}`), CreatedAt: now, UpdatedAt: now})
		if err := s.DeleteOrg(ctx, org1); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Config(ctx, org1); !errors.Is(err, scim.ErrNotEnabled) {
			t.Fatalf("after DeleteOrg = %v", err)
		}
		if n, _ := s.CountResources(ctx, org1); n != 0 {
			t.Fatalf("resources after DeleteOrg = %d", n)
		}
		if n, _ := s.CountResources(ctx, org2); n != 1 {
			t.Fatalf("other org's resources = %d", n)
		}
	})

	t.Run("Resources", func(t *testing.T) {
		s := newStore(t)
		u1 := &scim.Resource{ID: nitrouuid.NewString(), OrgID: org1, Kind: scim.KindUser, ExternalID: "e1", Name: "Bob@x.test", Data: []byte(`{"active":true}`), CreatedAt: now, UpdatedAt: now}
		u2 := &scim.Resource{ID: nitrouuid.NewString(), OrgID: org1, Kind: scim.KindUser, Name: "carl@x.test", Data: []byte(`{}`), CreatedAt: now.Add(time.Second), UpdatedAt: now}
		g1 := &scim.Resource{ID: nitrouuid.NewString(), OrgID: org1, Kind: scim.KindGroup, Name: "bob@x.test", Data: []byte(`{"members":[]}`), CreatedAt: now, UpdatedAt: now}
		for _, r := range []*scim.Resource{u2, u1, g1} {
			if err := s.SaveResource(ctx, r); err != nil {
				t.Fatal(err)
			}
		}
		dup := &scim.Resource{ID: nitrouuid.NewString(), OrgID: org1, Kind: scim.KindUser, Name: "BOB@x.test ", Data: []byte(`{}`), CreatedAt: now, UpdatedAt: now}
		if err := s.SaveResource(ctx, dup); !errors.Is(err, scim.ErrUniqueness) {
			t.Fatalf("duplicate name = %v", err)
		}
		list, err := s.Resources(ctx, org1, scim.KindUser)
		if err != nil || len(list) != 2 || list[0].ID != u1.ID || list[1].ID != u2.ID {
			t.Fatalf("Resources = %v, %v", list, err)
		}
		got, err := s.Resource(ctx, org1, scim.KindUser, u1.ID)
		if err != nil || got.ExternalID != "e1" || string(got.Data) != `{"active":true}` || got.Name != "Bob@x.test" {
			t.Fatalf("Resource = %+v, %v", got, err)
		}
		for _, miss := range [][3]string{{org2, scim.KindUser, u1.ID}, {org1, scim.KindGroup, u1.ID}, {org1, scim.KindUser, "not-a-uuid"}, {org1, scim.KindUser, nitrouuid.NewString()}} {
			if _, err := s.Resource(ctx, miss[0], miss[1], miss[2]); !errors.Is(err, scim.ErrNotFound) {
				t.Fatalf("Resource %v = %v", miss, err)
			}
		}
		u1.Name, u1.Data, u1.UpdatedAt = "robert@x.test", []byte(`{"active":false}`), now.Add(time.Hour)
		if err := s.SaveResource(ctx, u1); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Resource(ctx, org1, scim.KindUser, u1.ID); got.Name != "robert@x.test" || string(got.Data) != `{"active":false}` || !got.CreatedAt.Equal(now) {
			t.Fatalf("after replace = %+v", got)
		}
		if n, _ := s.CountResources(ctx, org1); n != 3 {
			t.Fatalf("CountResources = %d", n)
		}
		if err := s.DeleteResource(ctx, org2, scim.KindUser, u1.ID); !errors.Is(err, scim.ErrNotFound) {
			t.Fatalf("delete from another org = %v", err)
		}
		if err := s.DeleteResource(ctx, org1, scim.KindUser, u1.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteResource(ctx, org1, scim.KindUser, u1.ID); !errors.Is(err, scim.ErrNotFound) {
			t.Fatalf("delete twice = %v", err)
		}
	})
}
