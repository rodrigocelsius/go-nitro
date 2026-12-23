package webhooks_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/webhookstest"
)

var ctx = context.Background()

var events = webhooks.Define(
	webhooks.Event("invoice.paid", "An invoice was paid", map[string]any{"id": "inv_1"}),
	webhooks.Event("order.created", "An order was created", nil),
)

func kit(t *testing.T, cfg webhooks.Config) *webhookstest.Kit {
	t.Helper()
	return webhookstest.New(t, cfg, webhooks.WithCatalog(events))
}

func endpoint(t *testing.T, k *webhookstest.Kit, tenant, url string, types ...string) *webhooks.NewEndpoint {
	t.Helper()
	ep, err := k.WH.CreateEndpoint(ctx, tenant, webhooks.EndpointInput{URL: url, EventTypes: types})
	if err != nil {
		t.Fatal(err)
	}
	return ep
}

func publish(t *testing.T, k *webhookstest.Kit, tenant, typ string, payload any, opts ...webhooks.PublishOption) *webhooks.Message {
	t.Helper()
	m, err := k.WH.Publish(ctx, tenant, typ, payload, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func flush(t *testing.T, k *webhookstest.Kit) int {
	t.Helper()
	n, err := k.WH.Flush(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func delivery(t *testing.T, k *webhookstest.Kit, msgID string) *webhooks.Delivery {
	t.Helper()
	ds, err := k.Store.Deliveries(ctx, msgID)
	if err != nil || len(ds) != 1 {
		t.Fatalf("deliveries of %s: %+v %v", msgID, ds, err)
	}
	return ds[0]
}

func TestDeliveryHappyPath(t *testing.T) {
	k := kit(t, webhooks.Config{})
	rcv := webhookstest.NewReceiver(t)
	ep := endpoint(t, k, "t1", rcv.URL)
	if !strings.HasPrefix(ep.Secret, "whsec_") {
		t.Fatalf("secret %q", ep.Secret)
	}
	stored, _ := k.Store.EndpointByID(ctx, ep.ID)
	if !strings.HasPrefix(stored.Secret, "v1.") || strings.Contains(stored.Secret, ep.Secret[6:]) {
		t.Fatalf("secret not sealed: %q", stored.Secret)
	}
	m := publish(t, k, "t1", "invoice.paid", map[string]any{"id": "inv_1", "amount": 1500})
	if !strings.HasPrefix(m.ID, "msg_") {
		t.Fatalf("message id %q", m.ID)
	}
	if n := flush(t, k); n != 1 || rcv.Count() != 1 {
		t.Fatalf("flush %d, requests %d", n, rcv.Count())
	}
	rcv.Verify(t, ep.Secret)
	req := rcv.Requests()[0]
	if req.ID() != m.ID || req.Timestamp() == "" || req.Header.Get("Content-Type") != "application/json" || !strings.HasPrefix(req.Header.Get("User-Agent"), "nitro-webhooks/") {
		t.Fatalf("headers %v", req.Header)
	}
	var body struct {
		Type      string         `json:"type"`
		Timestamp time.Time      `json:"timestamp"`
		Data      map[string]any `json:"data"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil || body.Type != "invoice.paid" || body.Data["id"] != "inv_1" || !body.Timestamp.Equal(m.CreatedAt) {
		t.Fatalf("body %s: %v", req.Body, err)
	}
	d := delivery(t, k, m.ID)
	if d.Status != webhooks.DeliverySucceeded || d.Attempts != 1 || d.LastStatus != 200 {
		t.Fatalf("delivery %+v", d)
	}
	as, _ := k.Store.Attempts(ctx, m.ID)
	if len(as) != 1 || as[0].StatusCode != 200 || as[0].EndpointID != ep.ID || as[0].Error != "" {
		t.Fatalf("attempts %+v", as)
	}
	if flush(t, k) != 0 || rcv.Count() != 1 {
		t.Fatal("delivered twice")
	}
}

func TestResponseRules(t *testing.T) {
	cases := []struct {
		name     string
		resp     webhookstest.Response
		status   webhooks.DeliveryStatus
		code     int
		nextIn   time.Duration
		disabled bool
		errText  string
	}{
		{"500 retries after 5s", webhookstest.Response{Status: 500, Body: "boom"}, webhooks.DeliveryPending, 500, 5 * time.Second, false, ""},
		{"400 retries too", webhookstest.Response{Status: 400}, webhooks.DeliveryPending, 400, 5 * time.Second, false, ""},
		{"302 is a failure", webhookstest.Response{Status: 302, Header: map[string]string{"Location": "http://169.254.169.254/"}}, webhooks.DeliveryPending, 302, 5 * time.Second, false, ""},
		{"410 disables", webhookstest.Response{Status: 410}, webhooks.DeliveryFailed, 410, 0, true, ""},
		{"429 Retry-After", webhookstest.Response{Status: 429, Header: map[string]string{"Retry-After": "120"}}, webhooks.DeliveryPending, 429, 120 * time.Second, false, ""},
		{"503 Retry-After capped", webhookstest.Response{Status: 503, Header: map[string]string{"Retry-After": "999999"}}, webhooks.DeliveryPending, 503, 10 * time.Hour, false, ""},
		{"429 short Retry-After keeps the step", webhookstest.Response{Status: 429, Header: map[string]string{"Retry-After": "1"}}, webhooks.DeliveryPending, 429, 5 * time.Second, false, ""},
		{"timeout", webhookstest.Response{Delay: 2 * time.Second}, webhooks.DeliveryPending, 0, 5 * time.Second, false, "timeout"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			k := kit(t, webhooks.Config{Timeout: 200 * time.Millisecond})
			rcv := webhookstest.NewReceiver(t)
			rcv.Respond(c.resp)
			ep := endpoint(t, k, "t1", rcv.URL)
			m := publish(t, k, "t1", "invoice.paid", map[string]any{})
			now := k.Clock.Now()
			flush(t, k)
			d := delivery(t, k, m.ID)
			if d.Status != c.status || d.LastStatus != c.code || d.Attempts != 1 {
				t.Fatalf("delivery %+v", d)
			}
			if c.nextIn > 0 && !d.NextAt.Equal(now.Add(c.nextIn)) {
				t.Fatalf("next in %v, want %v", d.NextAt.Sub(now), c.nextIn)
			}
			got, _ := k.WH.Endpoint(ctx, "t1", ep.ID)
			if (got.Status == webhooks.EndpointDisabled) != c.disabled {
				t.Fatalf("endpoint %+v", got)
			}
			if c.disabled {
				if n := k.Last(webhooks.EventEndpointDisabled); n == nil || n.Reason != "gone" || n.EndpointID != ep.ID {
					t.Fatalf("notice %+v", n)
				}
			}
			as, _ := k.Store.Attempts(ctx, m.ID)
			if len(as) != 1 || as[0].Error != c.errText {
				t.Fatalf("attempt %+v", as)
			}
			if c.code == 500 && as[0].Response != "boom" {
				t.Fatalf("response %q", as[0].Response)
			}
			if c.code == 302 && rcv.Count() != 1 {
				t.Fatal("redirect followed")
			}
		})
	}
}

func TestResponseIsBounded(t *testing.T) {
	k := kit(t, webhooks.Config{MaxResponse: 10})
	rcv := webhookstest.NewReceiver(t)
	rcv.Respond(webhookstest.Response{Status: 500, Body: strings.Repeat("x", 1<<20)})
	endpoint(t, k, "t1", rcv.URL)
	m := publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	if as, _ := k.Store.Attempts(ctx, m.ID); len(as) != 1 || len(as[0].Response) != 10 {
		t.Fatalf("attempts %+v", as)
	}
}

func TestSchedule(t *testing.T) {
	k := kit(t, webhooks.Config{})
	rcv := webhookstest.NewReceiver(t)
	rcv.Default(webhookstest.Response{Status: 500})
	endpoint(t, k, "t1", rcv.URL)
	m := publish(t, k, "t1", "order.created", nil)
	for i, step := range append([]time.Duration{0}, webhooks.DefaultSchedule...) {
		k.Clock.Advance(step - time.Second)
		if step > 0 && flush(t, k) != 0 {
			t.Fatalf("attempt %d ran early", i+1)
		}
		k.Clock.Advance(time.Second)
		if flush(t, k) != 1 {
			t.Fatalf("attempt %d did not run", i+1)
		}
	}
	d := delivery(t, k, m.ID)
	if d.Status != webhooks.DeliveryFailed || d.Attempts != 8 || rcv.Count() != 8 {
		t.Fatalf("delivery %+v, requests %d", d, rcv.Count())
	}
	if n := k.Last(webhooks.EventMessageFailed); n == nil || n.MessageID != m.ID || n.TenantID != "t1" {
		t.Fatalf("notice %+v", n)
	}
	// Every attempt has its own timestamp and the same id.
	reqs := rcv.Requests()
	if reqs[0].ID() != reqs[7].ID() || reqs[0].Timestamp() == reqs[7].Timestamp() {
		t.Fatal("ids or timestamps")
	}
}

func TestIdempotencyAndFanOut(t *testing.T) {
	k := kit(t, webhooks.Config{})
	a, b, c := webhookstest.NewReceiver(t), webhookstest.NewReceiver(t), webhookstest.NewReceiver(t)
	endpoint(t, k, "t1", a.URL)
	endpoint(t, k, "t1", b.URL, "order.created")
	endpoint(t, k, "t2", c.URL)
	off := endpoint(t, k, "t1", a.URL+"?off")
	if err := k.WH.DisableEndpoint(ctx, "t1", off.ID); err != nil {
		t.Fatal(err)
	}
	m1 := publish(t, k, "t1", "invoice.paid", map[string]int{"n": 1}, webhooks.Key("inv_1"))
	m2 := publish(t, k, "t1", "invoice.paid", map[string]int{"n": 2}, webhooks.Key("inv_1"))
	if m1.ID != m2.ID || string(m2.Payload) != `{"n":1}` {
		t.Fatalf("idempotency: %s %s", m1.ID, m2.ID)
	}
	if m3 := publish(t, k, "t2", "invoice.paid", nil, webhooks.Key("inv_1")); m3.ID == m1.ID {
		t.Fatal("key shared across tenants")
	}
	flush(t, k)
	if a.Count() != 1 || b.Count() != 0 || c.Count() != 1 {
		t.Fatalf("fan-out a=%d b=%d c=%d", a.Count(), b.Count(), c.Count())
	}
	publish(t, k, "t1", "order.created", nil)
	flush(t, k)
	if a.Count() != 2 || b.Count() != 1 {
		t.Fatalf("filter a=%d b=%d", a.Count(), b.Count())
	}
	// No endpoint: the message is kept, nothing is sent.
	if m := publish(t, k, "t3", "order.created", nil); m.ID == "" {
		t.Fatal("message")
	}
}

func TestPublishValidation(t *testing.T) {
	k := kit(t, webhooks.Config{MaxPayload: 100})
	if _, err := k.WH.Publish(ctx, "t1", "invoice.void", nil); !errors.Is(err, webhooks.ErrUnknownEventType) {
		t.Fatalf("unknown type: %v", err)
	}
	if _, err := k.WH.Publish(ctx, "t1", "invoice.paid", strings.Repeat("x", 200)); !errors.Is(err, webhooks.ErrPayloadTooLarge) {
		t.Fatalf("large: %v", err)
	}
	if _, err := k.WH.Publish(ctx, "t1", "invoice.paid", json.RawMessage(`{bad`)); !errors.Is(err, webhooks.ErrInvalidInput) {
		t.Fatalf("raw: %v", err)
	}
	if _, err := k.WH.Publish(ctx, "t1", "invoice.paid", nil, webhooks.Key(strings.Repeat("k", 201))); !errors.Is(err, webhooks.ErrInvalidInput) {
		t.Fatalf("key: %v", err)
	}
	if _, err := k.WH.Publish(ctx, "t1", "invoice.paid", func() {}); !errors.Is(err, webhooks.ErrInvalidInput) {
		t.Fatalf("unmarshalable: %v", err)
	}
	if m, err := k.WH.Publish(ctx, "t1", "invoice.paid", []byte(`[1,2]`)); err != nil || string(m.Payload) != "[1,2]" {
		t.Fatalf("bytes: %v", err)
	}
}

func TestPublishFollowsTheAppTransaction(t *testing.T) {
	k := kit(t, webhooks.Config{})
	rcv := webhookstest.NewReceiver(t)
	endpoint(t, k, "t1", rcv.URL)
	for _, commit := range []bool{false, true} {
		txCtx, scope, _ := domain.BeginTxScope(ctx)
		m, err := k.WH.Publish(txCtx, "t1", "invoice.paid", nil, webhooks.Key("k"))
		if err != nil {
			t.Fatal(err)
		}
		if commit {
			scope.Commit(ctx)
		} else {
			scope.Rollback(ctx)
		}
		_, err = k.Store.MessageByID(ctx, m.ID)
		if commit != (err == nil) {
			t.Fatalf("commit=%v: %v", commit, err)
		}
	}
	if flush(t, k) != 1 {
		t.Fatal("deliveries")
	}
}

func TestEndpointValidation(t *testing.T) {
	wh, err := webhooks.New(webhooks.Config{Secret: webhookstest.Secret}, webhooks.WithCatalog(events))
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"http://example.com/hook", "https://127.0.0.1/hook", "https://localhost/x", "https://10.0.0.5/x",
		"https://[::1]/x", "https://u:p@example.com/x", "ftp://example.com", "https://example.com/\nx"} {
		if _, err := wh.CreateEndpoint(ctx, "t1", webhooks.EndpointInput{URL: u}); !errors.Is(err, webhooks.ErrInvalidInput) {
			t.Errorf("%q: %v", u, err)
		}
	}
	if _, err := wh.CreateEndpoint(ctx, "t1", webhooks.EndpointInput{URL: "https://example.com/h", EventTypes: []string{"invoice.void"}}); !errors.Is(err, webhooks.ErrUnknownEventType) {
		t.Fatalf("unknown filter: %v", err)
	}
	if _, err := wh.CreateEndpoint(ctx, "t1", webhooks.EndpointInput{URL: "https://example.com/h", Description: "a\x00b"}); !errors.Is(err, webhooks.ErrInvalidInput) {
		t.Fatalf("description: %v", err)
	}
	for i := range 20 {
		if _, err := wh.CreateEndpoint(ctx, "t1", webhooks.EndpointInput{URL: "https://example.com/h", EventTypes: []string{"invoice.paid", "invoice.paid"}}); err != nil {
			t.Fatalf("endpoint %d: %v", i, err)
		}
	}
	if _, err := wh.CreateEndpoint(ctx, "t1", webhooks.EndpointInput{URL: "https://example.com/h"}); !errors.Is(err, webhooks.ErrEndpointLimit) {
		t.Fatalf("limit: %v", err)
	}
	list, _ := wh.Endpoints(ctx, "t1")
	if len(list) != 20 || len(list[0].EventTypes) != 1 {
		t.Fatalf("endpoints %d %v", len(list), list[0].EventTypes)
	}
	if _, err := wh.Endpoint(ctx, "t2", list[0].ID); !errors.Is(err, webhooks.ErrNotFound) {
		t.Fatalf("other tenant: %v", err)
	}
}

func TestBreaker(t *testing.T) {
	k := kit(t, webhooks.Config{BreakerThreshold: 2, BreakerCooldown: 30 * time.Second})
	rcv := webhookstest.NewReceiver(t)
	rcv.Default(webhookstest.Response{Status: 500})
	endpoint(t, k, "t1", rcv.URL)
	var ids []string
	for range 5 {
		ids = append(ids, publish(t, k, "t1", "invoice.paid", nil).ID)
	}
	flush(t, k)
	if rcv.Count() != 2 {
		t.Fatalf("requests with the circuit open: %d", rcv.Count())
	}
	now := k.Clock.Now()
	waiting := 0
	for _, id := range ids {
		d := delivery(t, k, id)
		if d.Attempts == 0 {
			waiting++
			if !d.NextAt.Equal(now.Add(30 * time.Second)) {
				t.Fatalf("postponed to %v", d.NextAt.Sub(now))
			}
		}
	}
	if waiting != 3 {
		t.Fatalf("%d waiting", waiting)
	}
	// After the cooldown one probe goes; on success the rest follow: the 3
	// postponed and the 2 retries (due after 5s).
	rcv.Default(webhookstest.Response{Status: 200})
	k.Clock.Advance(30 * time.Second)
	flush(t, k)
	if rcv.Count() != 7 {
		t.Fatalf("after recovery: %d", rcv.Count())
	}
}

func TestConcurrentDispatchers(t *testing.T) {
	store := webhooks.NewMemoryStore()
	rcv := webhookstest.NewReceiver(t)
	var dispatchers []*webhooks.Webhooks
	for range 8 {
		wh, err := webhooks.New(webhooks.Config{Secret: webhookstest.Secret, Development: true, Workers: 4, PollInterval: 5 * time.Millisecond},
			webhooks.WithStore(store), webhooks.WithCatalog(events))
		if err != nil {
			t.Fatal(err)
		}
		dispatchers = append(dispatchers, wh)
	}
	if _, err := dispatchers[0].CreateEndpoint(ctx, "t1", webhooks.EndpointInput{URL: rcv.URL}); err != nil {
		t.Fatal(err)
	}
	const total = 1000
	for i := range total {
		if _, err := dispatchers[i%8].Publish(ctx, "t1", "invoice.paid", map[string]int{"i": i}); err != nil {
			t.Fatal(err)
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for _, wh := range dispatchers {
		wg.Go(func() { _ = wh.Start(runCtx) })
	}
	deadline := time.Now().Add(30 * time.Second)
	for rcv.Count() < total && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	wg.Wait()
	seen := map[string]int{}
	for _, r := range rcv.Requests() {
		seen[r.ID()]++
	}
	if len(seen) != total || rcv.Count() != total {
		t.Fatalf("%d distinct of %d requests, want %d each once", len(seen), rcv.Count(), total)
	}
	if n, _ := store.Pending(ctx); n != 0 {
		t.Fatalf("%d pending", n)
	}
}

func TestStartTwice(t *testing.T) {
	k := kit(t, webhooks.Config{})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- k.WH.Start(runCtx) }()
	time.Sleep(20 * time.Millisecond)
	if err := k.WH.Start(runCtx); !errors.Is(err, webhooks.ErrRunning) {
		t.Fatalf("second Start: %v", err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSignatureHeaderVerifiesWithSpecLibrary(t *testing.T) {
	k := kit(t, webhooks.Config{})
	rcv := webhookstest.NewReceiver(t)
	ep := endpoint(t, k, "t1", rcv.URL)
	publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	req := rcv.Requests()[0]
	key, _ := signature.ParseSecret(ep.Secret)
	if err := signature.Verify([][]byte{key}, req.Header.Get, req.Body, 0, k.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	other, _ := signature.ParseSecret(signature.NewSecret())
	if err := signature.Verify([][]byte{other}, req.Header.Get, req.Body, 0, k.Clock.Now()); err == nil {
		t.Fatal("verified with another secret")
	}
	_ = http.StatusOK
}
