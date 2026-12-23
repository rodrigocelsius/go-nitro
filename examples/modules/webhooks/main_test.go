package main

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/webhookstest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

const (
	acme   = "acme-token-0123456789"
	globex = "globex-token-0123456789"
)

// TestFlow: a tenant registers its receiver, places and pays an order, and
// the receiver gets both events, verified; another tenant sees none of it.
func TestFlow(t *testing.T) {
	t.Setenv("WEBHOOKS_SECRET", webhookstest.Secret)
	t.Setenv("WEBHOOKS_DEVELOPMENT", "true")
	t.Setenv("WEBHOOKS_SCHEDULE", "1s,1m")
	cfg, err := nitro.ConfigOf[webhooks.Config]()
	if err != nil || len(cfg.Schedule) != 2 || !cfg.Development {
		t.Fatalf("config from env: %+v %v", cfg, err)
	}
	k := webhookstest.New(t, cfg, webhooks.WithCatalog(Events))

	pub := nitro.New(nitro.Config{DisableTelemetry: true})
	Routes(pub, k.WH, ParseTenants(acme+":acme,"+globex+":globex,short:nope"))
	api := webhookstest.NewClient(t, webhookstest.Serve(t, pub))

	// Register first (the secret comes back once), then start the receiver
	// with it and point the endpoint there.
	r := api.Do("POST", "/webhooks/endpoints", map[string]any{"url": "http://127.0.0.1:9/later", "event_types": []string{"order.created", "order.paid"}},
		"Authorization", "Bearer "+acme)
	if r.Status != 201 {
		t.Fatalf("endpoint: %d %s", r.Status, r.Raw)
	}
	secret := r.Str("secret")
	var mu sync.Mutex
	var events []map[string]any
	rcv := nitro.New(nitro.Config{DisableTelemetry: true})
	Receiver(rcv, secret, func(_ context.Context, ev map[string]any) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}, webhooks.VerifyClock(k.Clock.Now))
	rcvURL := webhookstest.Serve(t, rcv)
	if r := api.Do("PATCH", "/webhooks/endpoints/"+r.Body["endpoint"].(map[string]any)["id"].(string),
		map[string]any{"url": rcvURL + "/hooks/orders"}, "Authorization", "Bearer "+acme); r.Status != 200 {
		t.Fatalf("patch: %d %s", r.Status, r.Raw)
	}

	r = api.Do("POST", "/orders", map[string]any{"total": 4200}, "Authorization", "Bearer "+acme)
	if r.Status != 201 {
		t.Fatalf("order: %d %s", r.Status, r.Raw)
	}
	id := r.Str("id")
	if r := api.Do("POST", "/orders/"+id+"/pay", nil, "Authorization", "Bearer "+acme); r.Status != 200 {
		t.Fatalf("pay: %d %s", r.Status, r.Raw)
	}
	if r := api.Do("POST", "/orders/"+id+"/pay", nil, "Authorization", "Bearer "+globex); r.Status != 404 {
		t.Fatalf("other tenant pays: %d", r.Status)
	}
	if _, err := k.WH.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	// Delivery order is not guaranteed: receivers use webhook-id and the payload.
	types := map[any]bool{}
	for _, ev := range events {
		types[ev["type"]] = true
	}
	if len(events) != 2 || !types["order.created"] || !types["order.paid"] {
		t.Fatalf("receiver got %v", events)
	}

	r = api.Do("GET", "/webhooks/messages", nil, "Authorization", "Bearer "+globex)
	if r.Status != 200 || len(r.Body["messages"].([]any)) != 0 {
		t.Fatalf("globex sees: %d %s", r.Status, r.Raw)
	}
	for _, tok := range []string{"", "short", "wrong-token-0123456789"} {
		if r := api.Do("GET", "/webhooks/endpoints", nil, "Authorization", "Bearer "+tok); r.Status != 401 {
			t.Fatalf("token %q: %d", tok, r.Status)
		}
	}
	if strings.Contains(string(api.Do("GET", "/webhooks/endpoints", nil, "Authorization", "Bearer "+acme).Raw), secret[6:]) {
		t.Fatal("secret in a listing")
	}
}
