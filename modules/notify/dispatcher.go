package notify

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/safehttp"
)

// ErrRunning is returned by a second Start on the same Notify.
var ErrRunning = errors.New("notify: dispatcher already running")

// Start runs Config.Workers delivery workers and the maintenance loop until
// ctx is done. Every replica may run it.
func (n *Notify) Start(ctx context.Context) error {
	n.runMu.Lock()
	if n.running {
		n.runMu.Unlock()
		return ErrRunning
	}
	n.running = true
	n.runMu.Unlock()
	defer func() {
		n.runMu.Lock()
		n.running = false
		n.runMu.Unlock()
	}()
	done := make(chan struct{})
	if n.relay != nil {
		go func() {
			for ctx.Err() == nil {
				if err := n.relay.Subscribe(ctx, n.hub.receive); err != nil && ctx.Err() == nil {
					n.log.Warn("notify: relay subscribe", "err", err)
					select {
					case <-ctx.Done():
					case <-time.After(time.Second):
					}
				}
			}
		}()
	}
	for range n.cfg.Workers {
		go func() { n.worker(ctx); done <- struct{}{} }()
	}
	go func() { n.maintain(ctx); done <- struct{}{} }()
	for range n.cfg.Workers + 1 {
		<-done
	}
	return nil
}

func (n *Notify) worker(ctx context.Context) {
	t := time.NewTicker(n.cfg.PollInterval)
	defer t.Stop()
	for ctx.Err() == nil {
		k, err := n.deliverNext(ctx)
		if err != nil && ctx.Err() == nil {
			n.log.Error("notify: claim", "err", err)
		}
		if k > 0 {
			continue
		}
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-n.wake:
		}
	}
}

// Flush delivers everything due now and returns how many deliveries it
// handled (tests and scripts; no Start needed).
func (n *Notify) Flush(ctx context.Context) (int, error) {
	total := 0
	for {
		k, err := n.deliverNext(ctx)
		total += k
		if err != nil || k == 0 {
			return total, err
		}
	}
}

func (n *Notify) deliverNext(ctx context.Context) (int, error) {
	now := n.now().UTC()
	ds, err := n.store.ClaimDeliveries(ctx, n.owner, now, now.Add(n.cfg.Lease), 1)
	if err != nil || len(ds) == 0 {
		return 0, err
	}
	for _, d := range ds {
		n.process(ctx, d)
	}
	return len(ds), nil
}

func (n *Notify) wait(attempts int) time.Duration {
	s := n.cfg.schedule
	if attempts-1 >= len(s) {
		return 0
	}
	w := s[attempts-1]
	return time.Duration(float64(w) * (1 + n.cfg.Jitter*n.jitter()))
}

func (n *Notify) event(kind EventKind, d *Delivery, category, reason string) Event {
	return Event{Kind: kind, TenantID: d.TenantID, RecipientID: d.RecipientID, NotificationID: d.NotificationID,
		DeliveryID: d.ID, Type: d.Type, Channel: d.Channel, Category: category, Reason: reason}
}

// process makes one attempt of a leased delivery.
func (n *Notify) process(ctx context.Context, d *Delivery) {
	now := n.now().UTC()
	ctx, sp := domain.DefaultTracer().Start(ctx, "notify.deliver")
	defer sp.End()
	sp.SetAttribute("notify.delivery_id", d.ID)
	sp.SetAttribute("notify.channel", string(d.Channel))
	sp.SetAttribute("notify.type", d.Type)
	meter := domain.DefaultMeter()
	meter.Histogram("notify.queue.delay_ms").Record(float64(now.Sub(d.NextAt).Milliseconds()))
	category := ""
	finish := func(f Finish, kind EventKind, reason string) {
		sp.SetAttribute("notify.result", string(f.Status))
		meter.Counter("notify.deliveries").Add(1, "channel", string(d.Channel), "result", string(f.Status))
		if err := n.store.FinishDelivery(ctx, d.ID, n.owner, f); err != nil {
			if !errors.Is(err, ErrLeaseLost) {
				n.log.Error("notify: finish delivery", "delivery_id", d.ID, "err", err)
			}
			return
		}
		if kind != "" {
			n.emit(ctx, n.event(kind, d, category, reason))
		}
	}
	skip := func(reason string) {
		finish(Finish{Status: DeliverySkipped, Attempts: d.Attempts, Error: reason}, EventSkipped, reason)
	}
	fail := func(reason string) {
		finish(Finish{Status: DeliveryFailed, Attempts: d.Attempts + 1, Error: reason}, EventFailed, reason)
	}

	nt, err := n.store.NotificationByID(ctx, d.NotificationID)
	if err != nil {
		skip("notification gone")
		return
	}
	if err := n.openData(nt); err != nil {
		fail("sealed data: " + err.Error())
		return
	}
	t, ok := n.types.Get(nt.Type)
	if !ok {
		fail("type no longer declared")
		return
	}
	category = t.Category
	if reason, err := n.preferenceSkip(ctx, t, nt.TenantID, nt.RecipientID, d.Channel); err != nil {
		n.retry(ctx, d, finish, err)
		return
	} else if reason != "" {
		skip(reason)
		return
	}
	if d.Channel == InApp {
		item, reason, err := n.inAppItem(ctx, t, nt, now)
		switch {
		case err != nil:
			fail("render: " + err.Error())
		case reason != "":
			skip(reason)
		default:
			err := n.store.InTx(ctx, func(ctx context.Context) error {
				if err := n.store.AddFeedItem(ctx, item); err != nil {
					return err
				}
				return n.store.FinishDelivery(ctx, d.ID, n.owner, Finish{Status: DeliverySent, Attempts: d.Attempts + 1, SentAt: &now})
			})
			if err != nil {
				n.retry(ctx, d, finish, err)
				return
			}
			meter.Counter("notify.deliveries").Add(1, "channel", string(d.Channel), "result", string(DeliverySent))
			n.hub.item(item)
			n.emit(ctx, n.event(EventSent, d, category, ""))
		}
		return
	}

	ch, ok := n.channels[d.Channel]
	if !ok {
		fail("channel not configured")
		return
	}
	r, err := n.recipient(ctx, nt)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrRecordNotFound) {
		skip("recipient not found")
		return
	}
	if err != nil {
		n.retry(ctx, d, finish, err)
		return
	}
	if d.Channel.External() && r.ID != "" {
		ok, err := n.store.TakeSendSlot(ctx, nt.TenantID, r.ID, d.Channel, d.ID, n.cfg.RateLimit, now, now.Add(n.cfg.RateWindow))
		if err != nil {
			n.retry(ctx, d, finish, err)
			return
		}
		if !ok {
			skip("rate limit")
			return
		}
		sent := false
		defer func() {
			if !sent { // the slot goes back: nothing reached the recipient
				if err := n.store.ReleaseSendSlot(context.WithoutCancel(ctx), d.ID, n.now().UTC()); err != nil {
					n.log.Error("notify: release send slot", "delivery_id", d.ID, "err", err)
				}
			}
		}()
		done := finish
		finish = func(f Finish, kind EventKind, reason string) {
			sent = f.Status == DeliverySent
			done(f, kind, reason)
		}
	}
	items := []json.RawMessage{nt.Data}
	if d.DigestKey != "" {
		folded, err := n.store.FoldDigest(ctx, d, now)
		if err != nil {
			n.retry(ctx, d, finish, err)
			return
		}
		// Every item of the digest, oldest first.
		all := append(folded, d)
		sort.SliceStable(all, func(i, j int) bool {
			if !all[i].CreatedAt.Equal(all[j].CreatedAt) {
				return all[i].CreatedAt.Before(all[j].CreatedAt)
			}
			return all[i].ID < all[j].ID
		})
		items = items[:0]
		for _, f := range all {
			if f.ID == d.ID {
				items = append(items, nt.Data)
			} else if fn, err := n.store.NotificationByID(ctx, f.NotificationID); err == nil {
				items = append(items, fn.Data)
			}
		}
	}
	msg, err := n.message(t, nt, d, r, items)
	if err != nil {
		fail("render: " + err.Error())
		return
	}
	dctx, cancel := context.WithTimeout(ctx, n.cfg.Timeout)
	start := time.Now()
	err = ch.Deliver(dctx, msg)
	cancel()
	meter.Histogram("notify.deliver.latency_ms").Record(float64(time.Since(start).Milliseconds()), "channel", string(d.Channel))
	switch {
	case err == nil:
		finish(Finish{Status: DeliverySent, Attempts: d.Attempts + 1, SentAt: &now}, EventSent, "")
	case IsPermanent(err):
		fail(errorText(err))
	default:
		n.retry(ctx, d, finish, err)
	}
}

// retry schedules the next attempt, or fails the delivery when the
// schedule is spent.
func (n *Notify) retry(_ context.Context, d *Delivery, finish func(Finish, EventKind, string), err error) {
	attempts := d.Attempts + 1
	if attempts > len(n.cfg.schedule) {
		finish(Finish{Status: DeliveryFailed, Attempts: attempts, Error: errorText(err)}, EventFailed, errorText(err))
		return
	}
	finish(Finish{Status: DeliveryPending, Attempts: attempts, NextAt: n.now().UTC().Add(n.wait(attempts)), Error: errorText(err)}, "", "")
}

func errorText(err error) string {
	// The resolved address stays private (no oracle for internal names).
	if errors.Is(err, safehttp.ErrBlockedAddress) {
		return safehttp.ErrBlockedAddress.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return clip(err.Error(), 500)
}

// recipient completes the stored recipient through the Resolver.
func (n *Notify) recipient(ctx context.Context, nt *Notification) (Recipient, error) {
	r := nt.Recipient
	if n.resolver == nil || r.ID == "" {
		return r, nil
	}
	got, err := n.resolver.Resolve(ctx, nt.TenantID, r.ID)
	if err != nil {
		return r, err
	}
	// What Send was given wins over the resolver.
	if r.Email == "" {
		r.Email = got.Email
	}
	if r.Phone == "" {
		r.Phone = got.Phone
	}
	if r.Name == "" {
		r.Name = got.Name
	}
	if r.Locale == "" {
		r.Locale = got.Locale
	}
	return r, nil
}

// message renders a delivery for its channel.
func (n *Notify) message(t *TypeDef, nt *Notification, d *Delivery, r Recipient, items []json.RawMessage) (*Message, error) {
	data, err := t.decode(nt.Data)
	if err != nil {
		return nil, err
	}
	var views []any
	for _, raw := range items {
		v, err := t.decode(raw)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	locale := n.localeOf(nt, r)
	unsub := ""
	if !t.Required && r.ID != "" && n.cfg.AppURL != "" {
		unsub = n.unsubscribeURL(nt.TenantID, r.ID, t.Category)
	}
	v := View{Data: data, Recipient: r, Items: views, Locale: locale, AppURL: n.cfg.AppURL, Unsubscribe: unsub}
	out, err := t.render(d.Channel, locale, v)
	if err != nil {
		return nil, err
	}
	return &Message{ID: d.ID, Notification: nt, Channel: d.Channel, Recipient: r, Locale: locale, Category: t.Category,
		Subject: out.Subject, Text: out.Text, HTML: out.HTML, Title: out.Title, Body: out.Body, URL: out.URL,
		Items: items, Unsubscribe: unsub}, nil
}
