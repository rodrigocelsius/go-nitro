package webhooks

import (
	"strings"
	"testing"
	"time"
)

func TestConfigDefaults(t *testing.T) {
	c := Config{Secret: strings.Repeat("s", 32)}
	if err := c.defaults(); err != nil {
		t.Fatal(err)
	}
	if c.Workers != 4 || c.Timeout != 15*time.Second || len(c.schedule) != 7 || c.Jitter != 0.2 || c.MaxPayload != 256<<10 ||
		c.MaxEndpoints != 20 || c.DisableAfter != 120*time.Hour || c.Lease != 45*time.Second || c.maxStep() != 10*time.Hour {
		t.Fatalf("defaults: %+v", c)
	}
	for name, bad := range map[string]Config{
		"short secret": {Secret: "x"},
		"bad step":     {Secret: strings.Repeat("s", 32), Schedule: []string{"5x"}},
		"lease":        {Secret: strings.Repeat("s", 32), Timeout: time.Minute, Lease: time.Second},
		"jitter":       {Secret: strings.Repeat("s", 32), Jitter: 0.9},
	} {
		if err := bad.defaults(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c = Config{Secret: strings.Repeat("s", 32), Schedule: []string{"1s", "2m"}, Jitter: -1}
	if err := c.defaults(); err != nil || len(c.schedule) != 2 || c.schedule[1] != 2*time.Minute || c.Jitter != 0 {
		t.Fatalf("custom: %+v %v", c, err)
	}
}

func TestCatalog(t *testing.T) {
	c := Define(Event("invoice.paid", "paid", nil), Event("order.created", "", nil))
	if c.Err() != nil || !c.Has("invoice.paid") || !c.Has(TestEvent) || c.Has("invoice") || len(c.All()) != 3 || c.All()[0].Name != TestEvent {
		t.Fatalf("catalog: %+v %v", c.All(), c.Err())
	}
	for _, bad := range []string{"invoice", "Invoice.paid", "a..b", ".a", "a.b-c", "invoice.paid"} {
		if Define(Event("invoice.paid", "", nil), Event(bad, "", nil)).Err() == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestEndpointSubscribed(t *testing.T) {
	if !(&Endpoint{}).Subscribed("a.b") || !(&Endpoint{EventTypes: []string{"a.b"}}).Subscribed("a.b") || (&Endpoint{EventTypes: []string{"a.b"}}).Subscribed("a.c") {
		t.Fatal("Subscribed")
	}
}
