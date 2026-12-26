package webhooks_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/webhookstest"
)

func TestFormats(t *testing.T) {
	broken := false
	old := webhooks.Format{HeaderPrefix: "svix",
		Events: func(typ string) bool { return typ == "invoice.paid" },
		Body: func(_ context.Context, m *webhooks.Message) ([]byte, error) {
			if broken {
				return nil, errors.New("not now")
			}
			return json.Marshal(map[string]any{"object": "event", "type": "old." + m.EventType, "data": m.Payload})
		}}
	k := webhookstest.New(t, webhooks.Config{}, webhooks.WithCatalog(events), webhooks.WithFormat("old", old))
	rcv := webhookstest.NewReceiver(t)
	if _, err := k.WH.CreateEndpoint(ctx, "t1", webhooks.EndpointInput{URL: rcv.URL, Format: "nope"}); !errors.Is(err, webhooks.ErrInvalidInput) {
		t.Fatalf("unknown format: %v", err)
	}
	ep, err := k.WH.CreateEndpoint(ctx, "t1", webhooks.EndpointInput{URL: rcv.URL, Format: "old"})
	if err != nil || ep.Format != "old" {
		t.Fatalf("%+v %v", ep, err)
	}
	publish(t, k, "t1", "order.created", map[string]any{"id": 1}) // has no place in the format
	publish(t, k, "t1", "invoice.paid", map[string]any{"id": "inv_1"})
	if n := flush(t, k); n != 1 {
		t.Fatalf("%d attempts", n)
	}
	r := rcv.Requests()[0]
	var body map[string]any
	if json.Unmarshal(r.Body, &body) != nil || body["type"] != "old.invoice.paid" {
		t.Fatalf("body %s", r.Body)
	}
	key, _ := signature.ParseSecret(ep.Secret)
	svix := func(name string) string { return r.Header.Get("svix" + name[len("webhook"):]) }
	for what, get := range map[string]func(string) string{"webhook-*": r.Header.Get, "svix-*": svix} {
		if err := signature.Verify([][]byte{key}, get, r.Body, 0, k.Clock.Now()); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}

	// A body that cannot be made is a failed attempt, tried again.
	broken = true
	m := publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	if d := delivery(t, k, m.ID); d.Status != webhooks.DeliveryPending || d.Attempts != 1 {
		t.Fatalf("%+v", d)
	}
	broken = false
	k.Clock.Advance(time.Hour)
	flush(t, k)
	if d := delivery(t, k, m.ID); d.Status != webhooks.DeliverySucceeded {
		t.Fatalf("%+v", d)
	}

	// Back to the standard envelope.
	none := ""
	if _, err := k.WH.UpdateEndpoint(ctx, "t1", ep.ID, webhooks.EndpointPatch{Format: &none}); err != nil {
		t.Fatal(err)
	}
	publish(t, k, "t1", "order.created", nil)
	flush(t, k)
	last := rcv.Requests()
	if h := last[len(last)-1].Header; h.Get("svix-id") != "" || h.Get("webhook-id") == "" {
		t.Errorf("headers %v", h)
	}
	if _, err := webhooks.New(webhooks.Config{Secret: "0123456789012345678901234567890123"}, webhooks.WithFormat("Bad Name", old)); err == nil {
		t.Error("an invalid format was accepted")
	}
}
