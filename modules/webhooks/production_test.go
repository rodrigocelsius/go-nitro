package webhooks_test

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/webhookstest"
)

func TestSecretRotation(t *testing.T) {
	k := kit(t, webhooks.Config{})
	rcv := webhookstest.NewReceiver(t)
	ep := endpoint(t, k, "t1", rcv.URL)
	secret, err := k.WH.RotateSecret(ctx, "t1", ep.ID)
	if err != nil || secret == ep.Secret || !strings.HasPrefix(secret, "whsec_") {
		t.Fatalf("RotateSecret = %q, %v", secret, err)
	}
	if n := k.Last(webhooks.EventSecretRotated); n == nil || n.EndpointID != ep.ID {
		t.Fatalf("notice %+v", n)
	}
	publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	req := rcv.Requests()[0]
	if len(strings.Fields(req.Signature())) != 2 {
		t.Fatalf("signatures during the overlap: %q", req.Signature())
	}
	for _, s := range []string{ep.Secret, secret} {
		key, _ := signature.ParseSecret(s)
		if err := signature.Verify([][]byte{key}, req.Header.Get, req.Body, 0, k.Clock.Now()); err != nil {
			t.Fatalf("receiver on %s…: %v", s[:10], err)
		}
	}
	k.Clock.Advance(24*time.Hour + time.Second)
	publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	req = rcv.Requests()[1]
	if len(strings.Fields(req.Signature())) != 1 {
		t.Fatalf("signatures after the overlap: %q", req.Signature())
	}
	old, _ := signature.ParseSecret(ep.Secret)
	if err := signature.Verify([][]byte{old}, req.Header.Get, req.Body, 0, k.Clock.Now()); err == nil {
		t.Fatal("old secret still signs")
	}
	if _, err := k.WH.RotateSecret(ctx, "t2", ep.ID); err == nil {
		t.Fatal("rotated another tenant's endpoint")
	}
}

func TestAutoDisable(t *testing.T) {
	k := kit(t, webhooks.Config{DisableAfter: time.Hour})
	rcv := webhookstest.NewReceiver(t)
	rcv.Default(webhookstest.Response{Status: 500})
	ep := endpoint(t, k, "t1", rcv.URL)
	start := k.Clock.Now()
	publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	got, _ := k.WH.Endpoint(ctx, "t1", ep.ID)
	if got.FailingSince == nil || !got.FailingSince.Equal(start) {
		t.Fatalf("failing since %v", got.FailingSince)
	}
	// A success clears it.
	rcv.Respond(webhookstest.Response{Status: 200})
	k.Clock.Advance(5 * time.Second)
	flush(t, k)
	if got, _ := k.WH.Endpoint(ctx, "t1", ep.ID); got.FailingSince != nil {
		t.Fatalf("not cleared: %v", got.FailingSince)
	}
	// Failing for longer than DisableAfter disables it.
	publish(t, k, "t1", "invoice.paid", nil)
	for _, step := range []time.Duration{0, 5 * time.Second, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour} {
		k.Clock.Advance(step)
		flush(t, k)
	}
	got, _ = k.WH.Endpoint(ctx, "t1", ep.ID)
	if got.Status != webhooks.EndpointDisabled || got.DisabledReason != "failing" {
		t.Fatalf("endpoint %+v", got)
	}
	if n := k.Last(webhooks.EventEndpointDisabled); n == nil || n.Reason != "failing" {
		t.Fatalf("notice %+v", n)
	}
	// Disabled endpoints get nothing, and Enable brings it back.
	before := rcv.Count()
	publish(t, k, "t1", "invoice.paid", nil)
	k.Clock.Advance(5 * time.Hour)
	flush(t, k)
	if rcv.Count() != before {
		t.Fatal("sent to a disabled endpoint")
	}
	if got, err := k.WH.EnableEndpoint(ctx, "t1", ep.ID); err != nil || got.Status != webhooks.EndpointActive || got.FailingSince != nil {
		t.Fatalf("enable: %+v %v", got, err)
	}
	if n := k.Last(webhooks.EventEndpointEnabled); n == nil {
		t.Fatal("enabled notice")
	}
}

func TestRetention(t *testing.T) {
	k := kit(t, webhooks.Config{Retention: time.Hour})
	rcv := webhookstest.NewReceiver(t)
	endpoint(t, k, "t1", rcv.URL)
	old := publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	k.Clock.Advance(2 * time.Hour)
	fresh := publish(t, k, "t1", "invoice.paid", nil)
	if n, err := k.WH.Maintain(ctx); err != nil || n != 1 {
		t.Fatalf("Maintain = %d, %v", n, err)
	}
	if _, err := k.Store.MessageByID(ctx, old.ID); err == nil {
		t.Fatal("old message kept")
	}
	if _, err := k.Store.MessageByID(ctx, fresh.ID); err != nil {
		t.Fatal("fresh message deleted")
	}
}

// meter captures counters.
type meter struct {
	mu sync.Mutex
	c  map[string]int64
	h  map[string]int
}

func (m *meter) Counter(name string) domain.Counter     { return counter{m, name} }
func (m *meter) Histogram(name string) domain.Histogram { return histogram{m, name} }
func (m *meter) Gauge(string) domain.Gauge              { return domain.NopMeter().Gauge("") }

type counter struct {
	m    *meter
	name string
}

func (c counter) Add(v int64, attrs ...string) {
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	c.m.c[c.name+"{"+strings.Join(attrs, "=")+"}"] += v
}

type histogram struct {
	m    *meter
	name string
}

func (h histogram) Record(float64, ...string) {
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	h.m.h[h.name]++
}

func TestTelemetry(t *testing.T) {
	m := &meter{c: map[string]int64{}, h: map[string]int{}}
	domain.SetDefaultMeter(m)
	defer domain.SetDefaultMeter(nil)
	k := kit(t, webhooks.Config{})
	rcv := webhookstest.NewReceiver(t)
	rcv.Respond(webhookstest.Response{Status: 500})
	endpoint(t, k, "t1", rcv.URL)
	publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	k.Clock.Advance(5 * time.Second)
	flush(t, k)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.c["webhooks.published{event_type=invoice.paid}"] != 1 || m.c["webhooks.attempts{result=retry}"] != 1 ||
		m.c["webhooks.attempts{result=succeeded}"] != 1 || m.h["webhooks.attempt.latency_ms"] != 2 || m.h["webhooks.queue.delay_ms"] != 2 {
		t.Fatalf("metrics %v %v", m.c, m.h)
	}
}

func TestLogsCarryNoSecretsOrBodies(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	k := webhookstest.New(t, webhooks.Config{DisableAfter: time.Minute}, webhooks.WithCatalog(events), webhooks.WithLogger(log))
	rcv := webhookstest.NewReceiver(t)
	rcv.Default(webhookstest.Response{Status: 500, Body: "receiver-says-secret-thing"})
	ep := endpoint(t, k, "t1", rcv.URL+"?token=query-secret")
	publish(t, k, "t1", "invoice.paid", map[string]string{"card": "payload-secret"})
	for range 4 {
		flush(t, k)
		k.Clock.Advance(time.Hour)
	}
	rcv.Respond(webhookstest.Response{Status: 410})
	publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	out := buf.String()
	if !strings.Contains(out, "endpoint disabled") {
		t.Fatalf("expected a log line, got %q", out)
	}
	for _, leak := range []string{ep.Secret, ep.Secret[6:], "payload-secret", "query-secret", "receiver-says-secret-thing"} {
		if strings.Contains(out, leak) {
			t.Fatalf("log leaks %q:\n%s", leak, out)
		}
	}
}

func TestWrongMasterSecretSendsNothing(t *testing.T) {
	k := kit(t, webhooks.Config{})
	rcv := webhookstest.NewReceiver(t)
	endpoint(t, k, "t1", rcv.URL)
	m := publish(t, k, "t1", "invoice.paid", nil)
	other, err := webhooks.New(webhooks.Config{Secret: strings.Repeat("z", 32), Development: true}, webhooks.WithStore(k.Store),
		webhooks.WithCatalog(events), webhooks.WithClock(k.Clock.Now), webhooks.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if rcv.Count() != 0 {
		t.Fatal("sent with a secret it could not open")
	}
	if d := delivery(t, k, m.ID); d.Status != webhooks.DeliveryPending || d.Attempts != 0 {
		t.Fatalf("delivery %+v", d)
	}
}
