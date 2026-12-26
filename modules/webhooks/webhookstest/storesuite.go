package webhookstest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
)

// StoreSuite checks a webhooks.Store against the contract. newStore must
// return an empty store for each call.
func StoreSuite(t *testing.T, newStore func(t *testing.T) webhooks.Store) {
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	seq := 0
	id := func() string {
		seq++
		return fmt.Sprintf("00000000-0000-4000-8000-%012d", seq)
	}
	newEndpoint := func(t *testing.T, s webhooks.Store, tenant string, at time.Time) *webhooks.Endpoint {
		t.Helper()
		e := &webhooks.Endpoint{ID: id(), TenantID: tenant, URL: "https://example.com/h", Description: "d",
			EventTypes: []string{"a.b", "c.d"}, Format: "f", Secret: "v1.sealed", Status: webhooks.EndpointActive, CreatedAt: at, UpdatedAt: at}
		if err := s.CreateEndpoint(ctx, e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	newMessage := func(t *testing.T, s webhooks.Store, tenant, key string, at time.Time, eps ...*webhooks.Endpoint) (*webhooks.Message, []*webhooks.Delivery) {
		t.Helper()
		m := &webhooks.Message{ID: "msg_" + id()[24:], TenantID: tenant, EventType: "a.b", Payload: json.RawMessage(`{"x":1}`), IdempotencyKey: key, CreatedAt: at}
		var ds []*webhooks.Delivery
		for _, e := range eps {
			ds = append(ds, &webhooks.Delivery{ID: id(), MessageID: m.ID, EndpointID: e.ID, TenantID: tenant, Status: webhooks.DeliveryPending, NextAt: at, CreatedAt: at, UpdatedAt: at})
		}
		if err := s.CreateMessage(ctx, m, ds); err != nil {
			t.Fatal(err)
		}
		return m, ds
	}

	t.Run("Endpoints", func(t *testing.T) {
		s := newStore(t)
		e1 := newEndpoint(t, s, "t1", now)
		e2 := newEndpoint(t, s, "t1", now.Add(time.Second))
		newEndpoint(t, s, "t2", now)
		got, err := s.EndpointByID(ctx, e1.ID)
		if err != nil || got.URL != e1.URL || got.TenantID != "t1" || got.Secret != "v1.sealed" || len(got.EventTypes) != 2 ||
			got.EventTypes[1] != "c.d" || got.Format != "f" || got.Status != webhooks.EndpointActive || !got.CreatedAt.Equal(now) || got.FailingSince != nil {
			t.Fatalf("EndpointByID = %+v, %v", got, err)
		}
		if _, err := s.EndpointByID(ctx, id()); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatalf("missing: %v", err)
		}
		if _, err := s.EndpointByID(ctx, "not-a-uuid"); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatalf("bad id: %v", err)
		}
		list, err := s.Endpoints(ctx, "t1")
		if err != nil || len(list) != 2 || list[0].ID != e1.ID || list[1].ID != e2.ID {
			t.Fatalf("Endpoints = %+v, %v", list, err)
		}
		until := now.Add(time.Hour)
		got.URL, got.EventTypes, got.Format, got.PrevSecret, got.PrevUntil, got.UpdatedAt = "https://example.org/x", nil, "", "v1.old", &until, now.Add(time.Minute) // #nosec G101 -- test data
		if err := s.UpdateEndpoint(ctx, got); err != nil {
			t.Fatal(err)
		}
		got, _ = s.EndpointByID(ctx, e1.ID)
		if got.URL != "https://example.org/x" || len(got.EventTypes) != 0 || got.Format != "" || got.PrevSecret != "v1.old" || got.PrevUntil == nil || !got.PrevUntil.Equal(until) {
			t.Fatalf("after update: %+v", got)
		}
		if err := s.UpdateEndpoint(ctx, &webhooks.Endpoint{ID: id()}); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatalf("update missing: %v", err)
		}
		// Failing: first write wins, nil clears.
		t1, t2 := now.Add(time.Minute), now.Add(time.Hour)
		if err := s.SetEndpointFailing(ctx, e1.ID, &t1); err != nil {
			t.Fatal(err)
		}
		if err := s.SetEndpointFailing(ctx, e1.ID, &t2); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.EndpointByID(ctx, e1.ID); got.FailingSince == nil || !got.FailingSince.Equal(t1) {
			t.Fatalf("failing since %v", got.FailingSince)
		}
		if err := s.SetEndpointFailing(ctx, e1.ID, nil); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.EndpointByID(ctx, e1.ID); got.FailingSince != nil {
			t.Fatal("not cleared")
		}
		if err := s.SetEndpointFailing(ctx, id(), nil); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatalf("failing missing: %v", err)
		}
		// Disable: one winner.
		var wins int
		var mu sync.Mutex
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if ok, err := s.DisableEndpoint(ctx, e2.ID, "gone", now); err == nil && ok {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		if wins != 1 {
			t.Fatalf("%d disablers won", wins)
		}
		if got, _ := s.EndpointByID(ctx, e2.ID); got.Status != webhooks.EndpointDisabled || got.DisabledReason != "gone" {
			t.Fatalf("disabled: %+v", got)
		}
		if _, err := s.DisableEndpoint(ctx, id(), "x", now); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatalf("disable missing: %v", err)
		}
	})

	t.Run("Messages", func(t *testing.T) {
		s := newStore(t)
		e := newEndpoint(t, s, "t1", now)
		m1, ds := newMessage(t, s, "t1", "k1", now, e)
		got, err := s.MessageByID(ctx, m1.ID)
		if err != nil || got.TenantID != "t1" || got.EventType != "a.b" || string(got.Payload) != `{"x":1}` || got.IdempotencyKey != "k1" || !got.CreatedAt.Equal(now) {
			t.Fatalf("MessageByID = %+v, %v", got, err)
		}
		if got, err := s.MessageByKey(ctx, "t1", "k1"); err != nil || got.ID != m1.ID {
			t.Fatalf("MessageByKey = %+v, %v", got, err)
		}
		if _, err := s.MessageByKey(ctx, "t2", "k1"); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatalf("other tenant's key: %v", err)
		}
		dup := &webhooks.Message{ID: "msg_dup", TenantID: "t1", EventType: "a.b", Payload: json.RawMessage(`{}`), IdempotencyKey: "k1", CreatedAt: now}
		if err := s.CreateMessage(ctx, dup, nil); !errors.Is(err, webhooks.ErrDuplicateKey) {
			t.Fatalf("duplicate key: %v", err)
		}
		newMessage(t, s, "t2", "k1", now)
		newMessage(t, s, "t1", "", now)
		newMessage(t, s, "t1", "", now)
		dl, err := s.Deliveries(ctx, m1.ID)
		if err != nil || len(dl) != 1 || dl[0].ID != ds[0].ID || dl[0].EndpointID != e.ID || dl[0].Status != webhooks.DeliveryPending || !dl[0].NextAt.Equal(now) {
			t.Fatalf("Deliveries = %+v, %v", dl, err)
		}
		// Listing: newest first, filters and cursor.
		var all []*webhooks.Message
		for i := range 5 {
			m, _ := newMessage(t, s, "t3", "", now.Add(time.Duration(i)*time.Minute))
			all = append(all, m)
		}
		list, err := s.Messages(ctx, webhooks.MessageQuery{TenantID: "t3", Limit: 2})
		if err != nil || len(list) != 2 || list[0].ID != all[4].ID || list[1].ID != all[3].ID {
			t.Fatalf("page 1 = %+v, %v", list, err)
		}
		list, _ = s.Messages(ctx, webhooks.MessageQuery{TenantID: "t3", Limit: 10, AfterAt: list[1].CreatedAt, AfterID: list[1].ID})
		if len(list) != 3 || list[0].ID != all[2].ID {
			t.Fatalf("page 2 = %+v", list)
		}
		if list, _ := s.Messages(ctx, webhooks.MessageQuery{TenantID: "t3", Since: now.Add(3 * time.Minute)}); len(list) != 2 {
			t.Fatalf("since: %d", len(list))
		}
		if list, _ := s.Messages(ctx, webhooks.MessageQuery{TenantID: "t3", EventType: "x.y"}); len(list) != 0 {
			t.Fatalf("type filter: %d", len(list))
		}
		// Same timestamp: the cursor still moves by id.
		for range 3 {
			newMessage(t, s, "t4", "", now)
		}
		seen := map[string]bool{}
		q := webhooks.MessageQuery{TenantID: "t4", Limit: 1}
		for range 3 {
			page, _ := s.Messages(ctx, q)
			if len(page) != 1 || seen[page[0].ID] {
				t.Fatalf("cursor on equal timestamps: %+v", page)
			}
			seen[page[0].ID] = true
			q.AfterAt, q.AfterID = page[0].CreatedAt, page[0].ID
		}
		if page, _ := s.Messages(ctx, q); len(page) != 0 {
			t.Fatalf("past the end: %+v", page)
		}
		// By endpoint: only what was sent to it, newest first, with the cursor.
		e1, e2 := newEndpoint(t, s, "t5", now), newEndpoint(t, s, "t5", now)
		var to1 []*webhooks.Message
		for i := range 4 {
			at := now.Add(time.Duration(i) * time.Minute)
			if i%2 == 0 {
				m, _ := newMessage(t, s, "t5", "", at, e1, e2)
				to1 = append(to1, m)
			} else {
				newMessage(t, s, "t5", "", at, e2)
			}
		}
		page, err := s.Messages(ctx, webhooks.MessageQuery{TenantID: "t5", EndpointID: e1.ID, Limit: 1})
		if err != nil || len(page) != 1 || page[0].ID != to1[1].ID {
			t.Fatalf("endpoint page 1 = %+v, %v", page, err)
		}
		page, _ = s.Messages(ctx, webhooks.MessageQuery{TenantID: "t5", EndpointID: e1.ID, Limit: 5, AfterAt: page[0].CreatedAt, AfterID: page[0].ID})
		if len(page) != 1 || page[0].ID != to1[0].ID {
			t.Fatalf("endpoint page 2 = %+v", page)
		}
		if page, _ := s.Messages(ctx, webhooks.MessageQuery{TenantID: "t5", EndpointID: e2.ID}); len(page) != 4 {
			t.Fatalf("endpoint 2: %d", len(page))
		}
		if page, _ := s.Messages(ctx, webhooks.MessageQuery{TenantID: "t1", EndpointID: e1.ID}); len(page) != 0 {
			t.Fatalf("another tenant's endpoint: %d", len(page))
		}
	})

	t.Run("Claim", func(t *testing.T) {
		s := newStore(t)
		e := newEndpoint(t, s, "t1", now)
		_, d1 := newMessage(t, s, "t1", "", now, e)
		_, d2 := newMessage(t, s, "t1", "", now.Add(time.Second), e)
		_, d3 := newMessage(t, s, "t1", "", now.Add(time.Hour), e)
		at := now.Add(time.Minute)
		got, err := s.ClaimDeliveries(ctx, "a", at, at.Add(time.Minute), 10)
		if err != nil || len(got) != 2 || got[0].ID != d1[0].ID || got[1].ID != d2[0].ID || got[0].LeaseOwner != "a" {
			t.Fatalf("claim = %+v, %v", got, err)
		}
		if again, _ := s.ClaimDeliveries(ctx, "b", at, at.Add(time.Minute), 10); len(again) != 0 {
			t.Fatalf("leased twice: %+v", again)
		}
		// An expired lease is free again.
		later := at.Add(2 * time.Minute)
		if again, _ := s.ClaimDeliveries(ctx, "b", later, later.Add(time.Minute), 1); len(again) != 1 || again[0].ID != d1[0].ID {
			t.Fatalf("expired lease: %+v", again)
		}
		// The old owner lost it.
		if err := s.FinishDelivery(ctx, d1[0].ID, "a", webhooks.Finish{Status: webhooks.DeliverySucceeded, Attempts: 1}); !errors.Is(err, webhooks.ErrLeaseLost) {
			t.Fatalf("lost lease: %v", err)
		}
		next := later.Add(5 * time.Second)
		a := &webhooks.Attempt{ID: id(), DeliveryID: d1[0].ID, MessageID: d1[0].MessageID, EndpointID: e.ID, At: later, StatusCode: 500, LatencyMS: 12, Response: "boom", Error: ""}
		if err := s.FinishDelivery(ctx, d1[0].ID, "b", webhooks.Finish{Status: webhooks.DeliveryPending, Attempts: 1, NextAt: next, LastStatus: 500, Attempt: a}); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishDelivery(ctx, d1[0].ID, "b", webhooks.Finish{Status: webhooks.DeliverySucceeded}); !errors.Is(err, webhooks.ErrLeaseLost) {
			t.Fatalf("finish twice: %v", err)
		}
		dl, _ := s.Deliveries(ctx, d1[0].MessageID)
		if dl[0].Attempts != 1 || dl[0].LastStatus != 500 || !dl[0].NextAt.Equal(next) || dl[0].LeaseUntil != nil || dl[0].LeaseOwner != "" {
			t.Fatalf("after finish: %+v", dl[0])
		}
		as, err := s.Attempts(ctx, d1[0].MessageID)
		if err != nil || len(as) != 1 || as[0].StatusCode != 500 || as[0].LatencyMS != 12 || as[0].Response != "boom" || !as[0].At.Equal(later) {
			t.Fatalf("Attempts = %+v, %v", as, err)
		}
		// d1's retry is due and d2's lease (owner a) has expired.
		if got, _ := s.ClaimDeliveries(ctx, "c", next, next.Add(time.Minute), 10); len(got) != 2 || got[0].ID != d2[0].ID || got[1].ID != d1[0].ID {
			t.Fatalf("retry due: %d", len(got))
		}
		if n, _ := s.Pending(ctx); n != 3 {
			t.Fatalf("pending %d", n)
		}
		_ = d3
	})

	t.Run("ClaimConcurrently", func(t *testing.T) {
		s := newStore(t)
		e := newEndpoint(t, s, "t1", now)
		const total = 200
		for range total {
			newMessage(t, s, "t1", "", now, e)
		}
		var mu sync.Mutex
		claimed := map[string]int{}
		var wg sync.WaitGroup
		for w := range 8 {
			wg.Go(func() {
				owner := fmt.Sprintf("w%d", w)
				for {
					ds, err := s.ClaimDeliveries(ctx, owner, now, now.Add(time.Hour), 3)
					if err != nil {
						t.Error(err)
						return
					}
					if len(ds) == 0 {
						return
					}
					mu.Lock()
					for _, d := range ds {
						claimed[d.ID]++
					}
					mu.Unlock()
					for _, d := range ds {
						if err := s.FinishDelivery(ctx, d.ID, owner, webhooks.Finish{Status: webhooks.DeliverySucceeded, Attempts: 1, LastStatus: 200}); err != nil {
							t.Error(err)
						}
					}
				}
			})
		}
		wg.Wait()
		if len(claimed) != total {
			t.Fatalf("%d of %d claimed", len(claimed), total)
		}
		for id, n := range claimed {
			if n != 1 {
				t.Fatalf("%s claimed %d times", id, n)
			}
		}
	})

	t.Run("Requeue", func(t *testing.T) {
		s := newStore(t)
		e1, e2 := newEndpoint(t, s, "t1", now), newEndpoint(t, s, "t1", now)
		m1, _ := newMessage(t, s, "t1", "", now, e1, e2)
		m2, _ := newMessage(t, s, "t1", "", now.Add(time.Hour), e1)
		other := newEndpoint(t, s, "t2", now)
		newMessage(t, s, "t2", "", now, other)
		finishAll := func(status webhooks.DeliveryStatus) {
			ds, _ := s.ClaimDeliveries(ctx, "x", now.Add(2*time.Hour), now.Add(3*time.Hour), 100)
			for _, d := range ds {
				if err := s.FinishDelivery(ctx, d.ID, "x", webhooks.Finish{Status: status, Attempts: 8, LastStatus: 500}); err != nil {
					t.Fatal(err)
				}
			}
		}
		finishAll(webhooks.DeliveryFailed)
		re := now.Add(4 * time.Hour)
		if n, err := s.Requeue(ctx, webhooks.RequeueQuery{TenantID: "t1", EndpointID: e1.ID, FailedOnly: true, Since: now.Add(time.Minute)}, re); err != nil || n != 1 {
			t.Fatalf("recover since: %d %v", n, err)
		}
		dl, _ := s.Deliveries(ctx, m2.ID)
		if dl[0].Status != webhooks.DeliveryPending || dl[0].Attempts != 0 || !dl[0].NextAt.Equal(re) {
			t.Fatalf("requeued: %+v", dl[0])
		}
		if n, _ := s.Requeue(ctx, webhooks.RequeueQuery{TenantID: "t1", MessageID: m1.ID}, re); n != 2 {
			t.Fatalf("resend message: %d", n)
		}
		// Pending ones are left alone; other tenants untouched.
		if n, _ := s.Requeue(ctx, webhooks.RequeueQuery{TenantID: "t1"}, re); n != 0 {
			t.Fatalf("pending requeued: %d", n)
		}
		if n, _ := s.Pending(ctx); n != 3 {
			t.Fatalf("pending %d", n)
		}
		ds, _ := s.ClaimDeliveries(ctx, "y", re, re.Add(time.Hour), 100)
		for _, d := range ds {
			_ = s.FinishDelivery(ctx, d.ID, "y", webhooks.Finish{Status: webhooks.DeliverySucceeded, Attempts: 1})
		}
		if n, _ := s.Requeue(ctx, webhooks.RequeueQuery{TenantID: "t1", FailedOnly: true}, re); n != 0 {
			t.Fatalf("succeeded recovered: %d", n)
		}
		if n, _ := s.Requeue(ctx, webhooks.RequeueQuery{TenantID: "t1", MessageID: m1.ID, EndpointID: e2.ID}, re); n != 1 {
			t.Fatalf("resend to one endpoint: %d", n)
		}
	})

	t.Run("DeleteAndPurge", func(t *testing.T) {
		s := newStore(t)
		e1, e2 := newEndpoint(t, s, "t1", now), newEndpoint(t, s, "t1", now)
		old, _ := newMessage(t, s, "t1", "old", now.Add(-48*time.Hour), e1, e2)
		fresh, _ := newMessage(t, s, "t1", "", now, e1, e2)
		ds, _ := s.ClaimDeliveries(ctx, "x", now, now.Add(time.Hour), 100)
		for _, d := range ds {
			a := &webhooks.Attempt{ID: id(), DeliveryID: d.ID, MessageID: d.MessageID, EndpointID: d.EndpointID, At: now, StatusCode: 200}
			if err := s.FinishDelivery(ctx, d.ID, "x", webhooks.Finish{Status: webhooks.DeliverySucceeded, Attempts: 1, Attempt: a}); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.DeleteEndpoint(ctx, e2.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.EndpointByID(ctx, e2.ID); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatal("endpoint kept")
		}
		if dl, _ := s.Deliveries(ctx, fresh.ID); len(dl) != 1 || dl[0].EndpointID != e1.ID {
			t.Fatalf("deliveries after delete: %+v", dl)
		}
		if as, _ := s.Attempts(ctx, fresh.ID); len(as) != 1 {
			t.Fatalf("attempts after delete: %+v", as)
		}
		if err := s.DeleteEndpoint(ctx, e2.ID); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatalf("delete twice: %v", err)
		}
		if ok, _ := s.Remember(ctx, "seen-old", now.Add(-time.Minute), now.Add(-time.Hour)); !ok {
			t.Fatal("remember")
		}
		n, err := s.Purge(ctx, now.Add(-24*time.Hour), now)
		if err != nil || n != 1 {
			t.Fatalf("Purge = %d, %v", n, err)
		}
		if _, err := s.MessageByID(ctx, old.ID); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatal("old message kept")
		}
		if _, err := s.MessageByKey(ctx, "t1", "old"); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatal("old key kept")
		}
		if dl, _ := s.Deliveries(ctx, old.ID); len(dl) != 0 {
			t.Fatal("old deliveries kept")
		}
		if as, _ := s.Attempts(ctx, old.ID); len(as) != 0 {
			t.Fatal("old attempts kept")
		}
		if _, err := s.MessageByID(ctx, fresh.ID); err != nil {
			t.Fatal("fresh message purged")
		}
		if ok, _ := s.Remember(ctx, "seen-old", now.Add(time.Hour), now); !ok {
			t.Fatal("expired id not purged")
		}
	})

	t.Run("Remember", func(t *testing.T) {
		s := newStore(t)
		if ok, err := s.Remember(ctx, "k", now.Add(time.Minute), now); err != nil || !ok {
			t.Fatalf("first: %v %v", ok, err)
		}
		if ok, err := s.Remember(ctx, "k", now.Add(time.Minute), now.Add(30*time.Second)); err != nil || ok {
			t.Fatalf("replay: %v %v", ok, err)
		}
		if ok, err := s.Remember(ctx, "k", now.Add(5*time.Minute), now.Add(2*time.Minute)); err != nil || !ok {
			t.Fatalf("after expiry: %v %v", ok, err)
		}
		var wins int
		var mu sync.Mutex
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if ok, err := s.Remember(ctx, "race", now.Add(time.Minute), now); err == nil && ok {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		if wins != 1 {
			t.Fatalf("%d first sightings", wins)
		}
	})

	t.Run("Transactions", func(t *testing.T) {
		s := newStore(t)
		boom := errors.New("boom")
		e := &webhooks.Endpoint{ID: id(), TenantID: "t1", URL: "https://example.com/h", Secret: "v1.s", Status: webhooks.EndpointActive, CreatedAt: now, UpdatedAt: now}
		m := &webhooks.Message{ID: "msg_tx", TenantID: "t1", EventType: "a.b", Payload: json.RawMessage(`{}`), IdempotencyKey: "k", CreatedAt: now}
		d := &webhooks.Delivery{ID: id(), MessageID: m.ID, EndpointID: e.ID, TenantID: "t1", Status: webhooks.DeliveryPending, NextAt: now, CreatedAt: now, UpdatedAt: now}
		err := s.InTx(ctx, func(ctx context.Context) error {
			if err := s.CreateEndpoint(ctx, e); err != nil {
				return err
			}
			if err := s.CreateMessage(ctx, m, []*webhooks.Delivery{d}); err != nil {
				return err
			}
			return s.InTx(ctx, func(ctx context.Context) error { return boom }) // nested joins
		})
		if !errors.Is(err, boom) {
			t.Fatalf("InTx = %v", err)
		}
		if _, err := s.EndpointByID(ctx, e.ID); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatal("endpoint survived the rollback")
		}
		if _, err := s.MessageByID(ctx, m.ID); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatal("message survived the rollback")
		}
		if _, err := s.MessageByKey(ctx, "t1", "k"); !errors.Is(err, webhooks.ErrRecordNotFound) {
			t.Fatal("key survived the rollback")
		}
		if n, _ := s.Pending(ctx); n != 0 {
			t.Fatal("deliveries survived the rollback")
		}
	})
}
