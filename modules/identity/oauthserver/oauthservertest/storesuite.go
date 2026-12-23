// Package oauthservertest checks oauthserver.Store implementations.
package oauthservertest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/oauthserver"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
)

// StoreSuite runs the contract of oauthserver.Store; newStore returns an
// empty store per call.
func StoreSuite(t *testing.T, newStore func(t *testing.T) oauthserver.Store) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	t.Run("Clients", func(t *testing.T) {
		s := newStore(t)
		c := &oauthserver.Client{ID: "c_1", Name: "Agent", RedirectURIs: []string{"https://a.test/cb", "http://127.0.0.1/cb"}, CreatedAt: now}
		if err := s.CreateClient(ctx, c); err != nil {
			t.Fatal(err)
		}
		got, err := s.ClientByID(ctx, "c_1")
		if err != nil || got.Name != "Agent" || !slices.Equal(got.RedirectURIs, c.RedirectURIs) || !got.CreatedAt.Equal(now) {
			t.Fatalf("ClientByID = %+v, %v", got, err)
		}
		if _, err := s.ClientByID(ctx, "c_2"); !errors.Is(err, oauthserver.ErrNotFound) {
			t.Fatalf("missing client = %v", err)
		}
		_ = s.CreateClient(ctx, &oauthserver.Client{ID: "c_old", Name: "Old", RedirectURIs: []string{"https://a.test/cb"}, CreatedAt: now.Add(-2 * time.Hour)})
		if n, err := s.CountClientsSince(ctx, now.Add(-time.Hour)); err != nil || n != 1 {
			t.Fatalf("CountClientsSince = %d, %v", n, err)
		}
	})

	t.Run("Codes", func(t *testing.T) {
		s := newStore(t)
		k := &oauthserver.Code{ID: nitrouuid.NewString(), Hash: "h1", ClientID: "c_1", AccountID: nitrouuid.NewString(), TenantID: "t1",
			Scopes: []string{"read", "write"}, AMR: []string{"pwd", "otp"}, RedirectURI: "https://a.test/cb", Challenge: "ch",
			ExpiresAt: now.Add(10 * time.Minute), CreatedAt: now}
		if err := s.CreateCode(ctx, k); err != nil {
			t.Fatal(err)
		}
		var wins atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got, err := s.ConsumeCode(ctx, "h1")
				if err == nil {
					wins.Add(1)
					if got.AccountID != k.AccountID || !slices.Equal(got.Scopes, k.Scopes) || !slices.Equal(got.AMR, k.AMR) ||
						got.RedirectURI != k.RedirectURI || got.Challenge != "ch" || got.TenantID != "t1" || !got.ExpiresAt.Equal(k.ExpiresAt) {
						t.Errorf("ConsumeCode = %+v", got)
					}
				} else if !errors.Is(err, oauthserver.ErrNotFound) {
					t.Errorf("ConsumeCode: %v", err)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 {
			t.Fatalf("%d winners", wins.Load())
		}
	})

	t.Run("Devices", func(t *testing.T) {
		s := newStore(t)
		d := &oauthserver.DeviceAuth{ID: nitrouuid.NewString(), Hash: "dh", UserCode: "BCDF-GHJK", ClientID: "cli", DeviceName: "laptop",
			Scopes: []string{"read"}, Status: oauthserver.DevicePending, ExpiresAt: now.Add(10 * time.Minute), CreatedAt: now}
		if err := s.CreateDevice(ctx, d); err != nil {
			t.Fatal(err)
		}
		got, err := s.DeviceByUserCode(ctx, "BCDF-GHJK", now)
		if err != nil || got.ID != d.ID || got.DeviceName != "laptop" || !slices.Equal(got.Scopes, []string{"read"}) || got.LastPollAt != nil {
			t.Fatalf("DeviceByUserCode = %+v, %v", got, err)
		}
		if _, err := s.DeviceByUserCode(ctx, "BCDF-GHJK", now.Add(time.Hour)); !errors.Is(err, oauthserver.ErrNotFound) {
			t.Fatalf("expired user code = %v", err)
		}
		if err := s.TouchDevice(ctx, d.ID, now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.DeviceByHash(ctx, "dh"); got == nil || got.LastPollAt == nil || !got.LastPollAt.Equal(now.Add(time.Second)) {
			t.Fatalf("after touch = %+v", got)
		}
		next := *got
		next.Status, next.AccountID, next.TenantID, next.AMR = oauthserver.DeviceApproved, nitrouuid.NewString(), "t1", []string{"pwd"}
		if ok, err := s.UpdateDevice(ctx, &next, oauthserver.DevicePending); err != nil || !ok {
			t.Fatalf("UpdateDevice = %v, %v", ok, err)
		}
		if ok, _ := s.UpdateDevice(ctx, &next, oauthserver.DevicePending); ok {
			t.Fatal("UpdateDevice from a stale status")
		}
		got, _ = s.DeviceByHash(ctx, "dh")
		if got.Status != oauthserver.DeviceApproved || got.AccountID != next.AccountID || got.TenantID != "t1" || !slices.Equal(got.AMR, []string{"pwd"}) {
			t.Fatalf("after update = %+v", got)
		}
		if _, err := s.DeviceByUserCode(ctx, "BCDF-GHJK", now); !errors.Is(err, oauthserver.ErrNotFound) {
			t.Fatalf("approved is not pending: %v", err)
		}
		if _, err := s.DeviceByHash(ctx, "nope"); !errors.Is(err, oauthserver.ErrNotFound) {
			t.Fatalf("missing device = %v", err)
		}
		_ = s.CreateCode(ctx, &oauthserver.Code{ID: nitrouuid.NewString(), Hash: "old", ClientID: "c", AccountID: nitrouuid.NewString(), ExpiresAt: now, CreatedAt: now})
		if n, err := s.DeleteExpired(ctx, now.Add(time.Hour)); err != nil || n != 2 {
			t.Fatalf("DeleteExpired = %d, %v", n, err)
		}
	})
}
