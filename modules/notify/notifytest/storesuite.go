package notifytest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

// UUID returns a random UUID v4 (ids of deliveries, feed items and chat
// targets).
func UUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func notificationID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "ntf_" + hex.EncodeToString(b)
}

// StoreSuite checks a notify.Store implementation; newStore returns an
// empty store per subtest.
func StoreSuite(t *testing.T, newStore func(t *testing.T) notify.Store) {
	ctx := context.Background()
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	mk := func(t *testing.T, s notify.Store, tenant, rcpt, typ, key string, at time.Time, chans ...notify.ChannelName) (*notify.Notification, []*notify.Delivery) {
		t.Helper()
		n := &notify.Notification{ID: notificationID(), TenantID: tenant, Type: typ, RecipientID: rcpt,
			Recipient: notify.Recipient{ID: rcpt, TenantID: tenant, Email: rcpt + "@example.com", Name: "Ana", Locale: "pt-BR"},
			Data:      json.RawMessage(`{"n":1}`), Locale: "pt", IdempotencyKey: key, SendAt: at, CreatedAt: at}
		var ds []*notify.Delivery
		for _, ch := range chans {
			ds = append(ds, &notify.Delivery{ID: UUID(), NotificationID: n.ID, TenantID: tenant, RecipientID: rcpt, Type: typ,
				Channel: ch, Status: notify.DeliveryPending, NextAt: at, CreatedAt: at, UpdatedAt: at})
		}
		if err := s.CreateNotification(ctx, n, ds); err != nil {
			t.Fatal(err)
		}
		return n, ds
	}

	t.Run("NotificationsAndKeys", func(t *testing.T) {
		s := newStore(t)
		n, ds := mk(t, s, "t1", "ana", "invoice.paid", "k1", t0, notify.Mail, notify.InApp)
		got, err := s.NotificationByID(ctx, n.ID)
		if err != nil || got.Recipient.Email != "ana@example.com" || got.Recipient.Locale != "pt-BR" || string(got.Data) != `{"n":1}` ||
			got.Locale != "pt" || !got.SendAt.Equal(t0) || got.IdempotencyKey != "k1" {
			t.Fatalf("by id %+v %v", got, err)
		}
		if k, err := s.NotificationByKey(ctx, "t1", "ana", "invoice.paid", "k1"); err != nil || k.ID != n.ID {
			t.Fatalf("by key %v %v", k, err)
		}
		for _, other := range [][4]string{{"t2", "ana", "invoice.paid", "k1"}, {"t1", "bia", "invoice.paid", "k1"}, {"t1", "ana", "x.y", "k1"}} {
			if _, err := s.NotificationByKey(ctx, other[0], other[1], other[2], other[3]); !errors.Is(err, notify.ErrRecordNotFound) {
				t.Fatalf("key leaked to %v: %v", other, err)
			}
		}
		dup := &notify.Notification{ID: notificationID(), TenantID: "t1", Type: "invoice.paid", RecipientID: "ana", IdempotencyKey: "k1", SendAt: t0, CreatedAt: t0}
		if err := s.CreateNotification(ctx, dup, nil); !errors.Is(err, notify.ErrDuplicateKey) {
			t.Fatalf("duplicate key: %v", err)
		}
		// Same key elsewhere, and no key twice, are fine.
		mk(t, s, "t2", "ana", "invoice.paid", "k1", t0)
		mk(t, s, "t1", "ana", "invoice.paid", "", t0)
		mk(t, s, "t1", "ana", "invoice.paid", "", t0)
		list, _ := s.Deliveries(ctx, n.ID)
		if len(list) != 2 {
			t.Fatalf("deliveries %d", len(list))
		}
		d, err := s.DeliveryByID(ctx, ds[0].ID)
		if err != nil || d.Channel != notify.Mail || d.Status != notify.DeliveryPending || !d.NextAt.Equal(t0) {
			t.Fatalf("delivery %+v %v", d, err)
		}
		if _, err := s.NotificationByID(ctx, "ntf_missing"); !errors.Is(err, notify.ErrRecordNotFound) {
			t.Fatal(err)
		}
		if _, err := s.DeliveryByID(ctx, "not-a-uuid"); !errors.Is(err, notify.ErrRecordNotFound) {
			t.Fatal(err)
		}
	})

	t.Run("ListDeliveries", func(t *testing.T) {
		s := newStore(t)
		for i := range 5 {
			mk(t, s, "t1", fmt.Sprint("r", i%2), "a.b", "", t0.Add(time.Duration(i)*time.Second), notify.Mail)
		}
		mk(t, s, "t2", "r0", "a.b", "", t0, notify.Mail)
		all, _ := s.ListDeliveries(ctx, notify.DeliveryQuery{TenantID: "t1"})
		if len(all) != 5 || !all[0].CreatedAt.After(all[4].CreatedAt) {
			t.Fatalf("list %d", len(all))
		}
		page, _ := s.ListDeliveries(ctx, notify.DeliveryQuery{TenantID: "t1", Limit: 2})
		next, _ := s.ListDeliveries(ctx, notify.DeliveryQuery{TenantID: "t1", Limit: 10, AfterAt: page[1].CreatedAt, AfterID: page[1].ID})
		if len(page) != 2 || len(next) != 3 || next[0].ID == page[1].ID {
			t.Fatalf("pages %d %d", len(page), len(next))
		}
		r0, _ := s.ListDeliveries(ctx, notify.DeliveryQuery{TenantID: "t1", RecipientID: "r0", Channel: notify.Mail, Type: "a.b", Status: notify.DeliveryPending})
		if len(r0) != 3 {
			t.Fatalf("filtered %d", len(r0))
		}
	})

	t.Run("ClaimAndFinish", func(t *testing.T) {
		s := newStore(t)
		_, ds := mk(t, s, "t1", "ana", "a.b", "", t0, notify.Mail)
		mk(t, s, "t1", "ana", "a.b", "", t0.Add(time.Hour), notify.Mail) // not due
		lease := t0.Add(time.Minute)
		got, err := s.ClaimDeliveries(ctx, "w1", t0, lease, 10)
		if err != nil || len(got) != 1 || got[0].ID != ds[0].ID || got[0].LeaseOwner != "w1" {
			t.Fatalf("claim %+v %v", got, err)
		}
		if again, _ := s.ClaimDeliveries(ctx, "w2", t0, lease, 10); len(again) != 0 {
			t.Fatal("claimed twice")
		}
		if err := s.FinishDelivery(ctx, ds[0].ID, "w2", notify.Finish{Status: notify.DeliverySent}); !errors.Is(err, notify.ErrLeaseLost) {
			t.Fatalf("foreign finish: %v", err)
		}
		// An expired lease is claimed again; the old owner lost it.
		late, _ := s.ClaimDeliveries(ctx, "w2", lease, lease.Add(time.Minute), 10)
		if len(late) != 1 {
			t.Fatal("expired lease not reclaimed")
		}
		if err := s.FinishDelivery(ctx, ds[0].ID, "w1", notify.Finish{Status: notify.DeliverySent}); !errors.Is(err, notify.ErrLeaseLost) {
			t.Fatalf("stale finish: %v", err)
		}
		next := t0.Add(5 * time.Minute)
		if err := s.FinishDelivery(ctx, ds[0].ID, "w2", notify.Finish{Status: notify.DeliveryPending, Attempts: 1, NextAt: next, Error: "503"}); err != nil {
			t.Fatal(err)
		}
		d, _ := s.DeliveryByID(ctx, ds[0].ID)
		if d.Status != notify.DeliveryPending || d.Attempts != 1 || !d.NextAt.Equal(next) || d.Error != "503" || d.LeaseUntil != nil {
			t.Fatalf("retry %+v", d)
		}
		claimed, _ := s.ClaimDeliveries(ctx, "w3", next, next.Add(time.Minute), 1)
		sent := next.Add(time.Second)
		if err := s.FinishDelivery(ctx, claimed[0].ID, "w3", notify.Finish{Status: notify.DeliverySent, Attempts: 2, SentAt: &sent}); err != nil {
			t.Fatal(err)
		}
		d, _ = s.DeliveryByID(ctx, ds[0].ID)
		if d.Status != notify.DeliverySent || d.SentAt == nil || !d.SentAt.Equal(sent) {
			t.Fatalf("sent %+v", d)
		}
		if n, _ := s.Pending(ctx); n != 1 {
			t.Fatalf("pending %d", n)
		}
		if err := s.Requeue(ctx, ds[0].ID, sent); err != nil {
			t.Fatal(err)
		}
		d, _ = s.DeliveryByID(ctx, ds[0].ID)
		if d.Status != notify.DeliveryPending || d.Attempts != 0 || !d.NextAt.Equal(sent) || d.SentAt != nil {
			t.Fatalf("requeued %+v", d)
		}
	})

	t.Run("SendSlots", func(t *testing.T) {
		s := newStore(t)
		t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		until := t0.Add(time.Hour)
		take := func(r, d string, now time.Time) bool {
			t.Helper()
			ok, err := s.TakeSendSlot(ctx, "t1", r, notify.Mail, d, 2, now, now.Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			return ok
		}
		// tries takes n fresh slots for r and counts the ones it got.
		tries := func(r string, now time.Time, n int) int {
			t.Helper()
			got := 0
			for range n {
				if take(r, UUID(), now) {
					got++
				}
			}
			return got
		}
		if got := tries("ana", t0, 3); got != 2 {
			t.Fatalf("limit 2: got %d slots", got)
		}
		if ok, _ := s.TakeSendSlot(ctx, "t1", "ana", notify.Push, UUID(), 2, t0, until); !ok {
			t.Fatal("another channel shares the slots")
		}
		if tries("bia", t0, 1) != 1 {
			t.Fatal("another recipient shares the slots")
		}
		// A released slot is free at once; a held one frees after its window.
		d := UUID()
		if !take("cid", d, t0) || tries("cid", t0, 1) != 1 {
			t.Fatal("cid")
		}
		if err := s.ReleaseSendSlot(ctx, d, t0); err != nil {
			t.Fatal(err)
		}
		if got := tries("cid", t0, 2); got != 1 {
			t.Fatalf("after release: got %d slots, want 1", got)
		}
		if got := tries("ana", until, 3); got != 2 {
			t.Fatalf("after the window: got %d slots, want 2", got)
		}
		// 32 workers, limit 5: exactly 5 win.
		var wins atomic.Int64
		var wg sync.WaitGroup
		for range 32 {
			wg.Go(func() {
				ok, err := s.TakeSendSlot(ctx, "t1", "dan", notify.Mail, UUID(), 5, t0, until)
				if err != nil {
					t.Error(err)
				}
				if ok {
					wins.Add(1)
				}
			})
		}
		wg.Wait()
		if wins.Load() != 5 {
			t.Fatalf("limit 5 let %d through", wins.Load())
		}
	})

	t.Run("ConcurrentClaims", func(t *testing.T) {
		s := newStore(t)
		for range 40 {
			mk(t, s, "t1", "ana", "a.b", "", t0, notify.Mail)
		}
		var mu sync.Mutex
		seen := map[string]int{}
		var wg sync.WaitGroup
		for w := range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					got, err := s.ClaimDeliveries(ctx, fmt.Sprint("w", w), t0, t0.Add(time.Minute), 3)
					if err != nil {
						t.Error(err)
						return
					}
					if len(got) == 0 {
						return
					}
					mu.Lock()
					for _, d := range got {
						seen[d.ID]++
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if len(seen) != 40 {
			t.Fatalf("claimed %d of 40", len(seen))
		}
		for id, n := range seen {
			if n != 1 {
				t.Fatalf("%s claimed %d times", id, n)
			}
		}
	})

	t.Run("Digest", func(t *testing.T) {
		s := newStore(t)
		var ds []*notify.Delivery
		for i := range 3 {
			at := t0.Add(time.Duration(i) * time.Minute)
			n := &notify.Notification{ID: notificationID(), TenantID: "t1", Type: "c.added", RecipientID: "ana", SendAt: at, CreatedAt: at}
			d := &notify.Delivery{ID: UUID(), NotificationID: n.ID, TenantID: "t1", RecipientID: "ana", Type: "c.added", Channel: notify.Mail,
				Status: notify.DeliveryPending, NextAt: t0.Add(10 * time.Minute), DigestKey: "digest-c-added-t1-ana", CreatedAt: at, UpdatedAt: at}
			if err := s.CreateNotification(ctx, n, []*notify.Delivery{d}); err != nil {
				t.Fatal(err)
			}
			ds = append(ds, d)
		}
		due, ok, err := s.DigestDue(ctx, "digest-c-added-t1-ana", notify.Mail)
		if err != nil || !ok || !due.Equal(t0.Add(10*time.Minute)) {
			t.Fatalf("due %v %v %v", due, ok, err)
		}
		if _, ok, _ := s.DigestDue(ctx, "digest-c-added-t1-ana", notify.SMS); ok {
			t.Fatal("due on another channel")
		}
		now := t0.Add(10 * time.Minute)
		got, _ := s.ClaimDeliveries(ctx, "w1", now, now.Add(time.Minute), 1)
		folded, err := s.FoldDigest(ctx, got[0], now)
		if err != nil || len(folded) != 2 {
			t.Fatalf("folded %d %v", len(folded), err)
		}
		if folded[0].CreatedAt.After(folded[1].CreatedAt) {
			t.Fatal("folded not oldest first")
		}
		for _, f := range folded {
			if f.Status != notify.DeliverySkipped || f.FoldedInto != got[0].ID {
				t.Fatalf("folded %+v", f)
			}
		}
		if _, ok, _ := s.DigestDue(ctx, "digest-c-added-t1-ana", notify.Mail); ok {
			t.Fatal("a leased (sending) digest is joined")
		}
		if len(ds) != 3 {
			t.Fatal(len(ds))
		}
	})

	t.Run("Feed", func(t *testing.T) {
		s := newStore(t)
		var ids []string
		for i := range 5 {
			it := &notify.FeedItem{ID: UUID(), TenantID: "t1", RecipientID: "ana", NotificationID: notificationID(), Type: "a.b",
				Title: fmt.Sprint("t", i), Body: "b", URL: "https://x.test", Data: json.RawMessage(`{"i":1}`), CreatedAt: t0.Add(time.Duration(i) * time.Second)}
			if err := s.AddFeedItem(ctx, it); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, it.ID)
		}
		other := &notify.FeedItem{ID: UUID(), TenantID: "t2", RecipientID: "ana", NotificationID: notificationID(), Type: "a.b", Title: "x", CreatedAt: t0}
		_ = s.AddFeedItem(ctx, other)
		list, _ := s.FeedItems(ctx, notify.FeedQuery{TenantID: "t1", RecipientID: "ana", Limit: 3})
		if len(list) != 3 || list[0].Title != "t4" || string(list[0].Data) != `{"i":1}` {
			t.Fatalf("feed %+v", list)
		}
		rest, _ := s.FeedItems(ctx, notify.FeedQuery{TenantID: "t1", RecipientID: "ana", AfterAt: list[2].CreatedAt, AfterID: list[2].ID})
		if len(rest) != 2 || rest[0].Title != "t1" {
			t.Fatalf("rest %+v", rest)
		}
		if n, _ := s.UnreadCount(ctx, "t1", "ana"); n != 5 {
			t.Fatalf("unread %d", n)
		}
		if err := s.MarkRead(ctx, "t1", "ana", ids[0], t0); err != nil {
			t.Fatal(err)
		}
		for _, bad := range [][3]string{{"t2", "ana", ids[1]}, {"t1", "bia", ids[1]}, {"t1", "ana", other.ID}, {"t1", "ana", "nope"}} {
			if err := s.MarkRead(ctx, bad[0], bad[1], bad[2], t0); !errors.Is(err, notify.ErrRecordNotFound) {
				t.Fatalf("mark read %v: %v", bad, err)
			}
			if err := s.ArchiveFeedItem(ctx, bad[0], bad[1], bad[2], t0); !errors.Is(err, notify.ErrRecordNotFound) {
				t.Fatalf("archive %v: %v", bad, err)
			}
		}
		unread, _ := s.FeedItems(ctx, notify.FeedQuery{TenantID: "t1", RecipientID: "ana", UnreadOnly: true})
		if len(unread) != 4 {
			t.Fatalf("unread list %d", len(unread))
		}
		if err := s.ArchiveFeedItem(ctx, "t1", "ana", ids[1], t0); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.MarkAllRead(ctx, "t1", "ana", t0); n != 3 {
			t.Fatalf("mark all %d", n)
		}
		if n, _ := s.UnreadCount(ctx, "t1", "ana"); n != 0 {
			t.Fatalf("unread after all %d", n)
		}
		if n, _ := s.UnreadCount(ctx, "t2", "ana"); n != 1 {
			t.Fatal("other tenant touched")
		}
		all, _ := s.FeedItems(ctx, notify.FeedQuery{TenantID: "t1", RecipientID: "ana"})
		if len(all) != 4 || all[0].ReadAt == nil {
			t.Fatalf("archived listed or not read: %d", len(all))
		}
	})

	t.Run("PreferencesAndChatTargets", func(t *testing.T) {
		s := newStore(t)
		if err := s.SetPreferences(ctx, "t1", "ana", []notify.Preference{{Category: "billing", Channel: notify.Mail, Enabled: false},
			{Category: "billing", Channel: notify.InApp, Enabled: true}}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetPreferences(ctx, "t1", "ana", []notify.Preference{{Category: "billing", Channel: notify.Mail, Enabled: true}}); err != nil {
			t.Fatal(err)
		}
		p, _ := s.Preferences(ctx, "t1", "ana")
		if len(p) != 2 || !p[0].Enabled || !p[1].Enabled {
			t.Fatalf("prefs %+v", p)
		}
		if p, _ := s.Preferences(ctx, "t2", "ana"); len(p) != 0 {
			t.Fatal("prefs leaked across tenants")
		}
		c := &notify.ChatTarget{ID: UUID(), TenantID: "t1", Kind: "slack", URL: "sealed", Description: "ops", Categories: []string{"billing", "security"}, CreatedAt: t0}
		if err := s.CreateChatTarget(ctx, c); err != nil {
			t.Fatal(err)
		}
		list, _ := s.ChatTargets(ctx, "t1")
		if len(list) != 1 || list[0].URL != "sealed" || len(list[0].Categories) != 2 {
			t.Fatalf("chat %+v", list)
		}
		if list, _ := s.ChatTargets(ctx, "t2"); len(list) != 0 {
			t.Fatal("chat leaked")
		}
		if err := s.DeleteChatTarget(ctx, "t2", c.ID); !errors.Is(err, notify.ErrRecordNotFound) {
			t.Fatal("deleted across tenants")
		}
		if err := s.DeleteChatTarget(ctx, "t1", c.ID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("Devices", func(t *testing.T) {
		s := newStore(t)
		d := &notify.Device{ID: UUID(), TenantID: "t1", RecipientID: "ana", Kind: "fcm", Token: "sealed-1", TokenHash: "h1", CreatedAt: t0, LastSeenAt: t0}
		got, err := s.SaveDevice(ctx, d)
		if err != nil || got.ID != d.ID || got.Token != "sealed-1" {
			t.Fatalf("save %+v %v", got, err)
		}
		// Same hash: the row is refreshed, not duplicated.
		again, err := s.SaveDevice(ctx, &notify.Device{ID: UUID(), TenantID: "t1", RecipientID: "ana", Kind: "fcm", Token: "sealed-2",
			TokenHash: "h1", CreatedAt: t0.Add(time.Hour), LastSeenAt: t0.Add(time.Hour)})
		if err != nil || again.ID != d.ID || again.Token != "sealed-2" || !again.LastSeenAt.Equal(t0.Add(time.Hour)) || !again.CreatedAt.Equal(t0) {
			t.Fatalf("refresh %+v %v", again, err)
		}
		_, _ = s.SaveDevice(ctx, &notify.Device{ID: UUID(), TenantID: "t1", RecipientID: "ana", Kind: "webpush", Token: "s", TokenHash: "h1", CreatedAt: t0, LastSeenAt: t0})
		_, _ = s.SaveDevice(ctx, &notify.Device{ID: UUID(), TenantID: "t2", RecipientID: "ana", Kind: "fcm", Token: "s", TokenHash: "h1", CreatedAt: t0, LastSeenAt: t0})
		list, _ := s.Devices(ctx, "t1", "ana")
		if len(list) != 2 || list[0].ID != d.ID {
			t.Fatalf("devices %+v", list)
		}
		if err := s.DeleteDevice(ctx, "t2", "ana", d.ID); !errors.Is(err, notify.ErrRecordNotFound) {
			t.Fatal("deleted across tenants")
		}
		if err := s.DeleteDevice(ctx, "t1", "bia", d.ID); !errors.Is(err, notify.ErrRecordNotFound) {
			t.Fatal("deleted across recipients")
		}
		if err := s.DeleteDevice(ctx, "t1", "ana", d.ID); err != nil {
			t.Fatal(err)
		}
		if list, _ := s.Devices(ctx, "t1", "ana"); len(list) != 1 {
			t.Fatal("not deleted")
		}
	})

	t.Run("PurgeAndTransactions", func(t *testing.T) {
		s := newStore(t)
		old, ods := mk(t, s, "t1", "ana", "a.b", "k", t0, notify.Mail)
		got, _ := s.ClaimDeliveries(ctx, "w", t0, t0.Add(time.Minute), 1)
		_ = s.FinishDelivery(ctx, got[0].ID, "w", notify.Finish{Status: notify.DeliverySent, Attempts: 1})
		waiting, _ := mk(t, s, "t1", "ana", "a.b", "", t0.Add(-time.Hour), notify.Mail) // still pending
		fresh, _ := mk(t, s, "t1", "ana", "a.b", "", t0.Add(48*time.Hour), notify.Mail)
		_ = s.AddFeedItem(ctx, &notify.FeedItem{ID: UUID(), TenantID: "t1", RecipientID: "ana", NotificationID: old.ID, Type: "a.b", CreatedAt: t0})
		n, err := s.Purge(ctx, t0.Add(24*time.Hour))
		if err != nil || n != 2 {
			t.Fatalf("purged %d %v", n, err)
		}
		if _, err := s.NotificationByID(ctx, old.ID); !errors.Is(err, notify.ErrRecordNotFound) {
			t.Fatal("old notification kept")
		}
		if _, err := s.DeliveryByID(ctx, ods[0].ID); !errors.Is(err, notify.ErrRecordNotFound) {
			t.Fatal("old delivery kept")
		}
		for _, id := range []string{waiting.ID, fresh.ID} {
			if _, err := s.NotificationByID(ctx, id); err != nil {
				t.Fatal("pending or fresh notification purged")
			}
		}
		// The key is free again once purged.
		mk(t, s, "t1", "ana", "a.b", "k", t0)

		boom := errors.New("boom")
		var rolled *notify.Notification
		err = s.InTx(ctx, func(ctx context.Context) error {
			rolled = &notify.Notification{ID: notificationID(), TenantID: "t1", Type: "a.b", RecipientID: "ana", SendAt: t0, CreatedAt: t0}
			if err := s.CreateNotification(ctx, rolled, nil); err != nil {
				return err
			}
			if err := s.AddFeedItem(ctx, &notify.FeedItem{ID: UUID(), TenantID: "t9", RecipientID: "ana", NotificationID: rolled.ID, Type: "a.b", CreatedAt: t0}); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatal(err)
		}
		if _, err := s.NotificationByID(ctx, rolled.ID); !errors.Is(err, notify.ErrRecordNotFound) {
			t.Fatal("rolled-back notification kept")
		}
		if n, _ := s.UnreadCount(ctx, "t9", "ana"); n != 0 {
			t.Fatal("rolled-back feed item kept")
		}
	})
}
