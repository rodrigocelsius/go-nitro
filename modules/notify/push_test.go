package notify_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3/notifytest"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

var pushTypes = notify.Define(fstest.MapFS{"msg.new/push.txt": {Data: []byte("New message\nfrom {{.Data.Text}}")}},
	notify.Type("msg.new", notify.Channels(notify.Push), notify.Sample(comment{Text: "Ana"})))

func TestPushDevices(t *testing.T) {
	fcm := notifytest.NewPushSender("fcm")
	wp := notifytest.NewPushSender("webpush")
	wp.PubKey = "BPublicKey"
	k := notifytest.New(t, pushTypes, notify.WithPush(fcm, wp))
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	k.Mount(app, "/notifications", notify.RecipientOf(func(c *nitro.Ctx) (string, string, error) {
		return c.Header("X-Tenant"), c.Header("X-User"), nil
	}))
	base := notifytest.Serve(t, app)
	t.Cleanup(k.CloseStreams)
	ana, bia := as(t, base, "t1", "ana"), as(t, base, "t1", "bia")

	if r := ana.Do("GET", "/notifications/devices/config", nil); !strings.Contains(string(r.Raw), `"webpush":"BPublicKey"`) {
		t.Fatalf("config %s", r.Raw)
	}
	r := ana.Do("POST", "/notifications/devices", map[string]string{"kind": "fcm", "token": "tok-1"})
	if r.Status != 201 || strings.Contains(string(r.Raw), "tok-1") {
		t.Fatalf("register %d %s", r.Status, r.Raw)
	}
	id := r.Body["device"].(map[string]any)["id"].(string)
	if r := ana.Do("POST", "/notifications/devices", map[string]string{"kind": "fcm", "token": "tok-1"}); r.Body["device"].(map[string]any)["id"] != id {
		t.Fatal("same token registered twice")
	}
	for _, bad := range []map[string]string{{"kind": "apns", "token": "x"}, {"kind": "fcm", "token": "bad token"}, {"kind": "fcm", "token": ""}} {
		if r := ana.Do("POST", "/notifications/devices", bad); r.Status != 422 {
			t.Fatalf("%v: %d", bad, r.Status)
		}
	}
	ana.Do("POST", "/notifications/devices", map[string]string{"kind": "webpush", "token": "gone-sub"})
	ana.Do("POST", "/notifications/devices", map[string]string{"kind": "fcm", "token": "fail-1"})
	stored, _ := k.Store().Devices(bg, "t1", "ana")
	for _, d := range stored {
		if !strings.HasPrefix(d.Token, "v1.") || strings.Contains(d.Token, "tok") {
			t.Fatalf("token not sealed: %q", d.Token)
		}
	}
	if r := bia.Do("DELETE", "/notifications/devices/"+id, nil); r.Status != 404 {
		t.Fatalf("foreign delete %d", r.Status)
	}
	if r := bia.Do("GET", "/notifications/devices", nil); strings.Contains(string(r.Raw), id) {
		t.Fatal("bia sees ana's devices")
	}

	if _, err := k.Send(bg, "msg.new", notify.To("ana"), comment{Text: "Bia"}, notify.Tenant("t1")); err != nil {
		t.Fatal(err)
	}
	k.Flush(t)
	sent := fcm.Sent()
	if len(sent) != 1 || sent[0].Token != "tok-1" || sent[0].Message.Title != "New message" || sent[0].Message.Body != "from Bia" {
		t.Fatalf("pushed %+v", sent)
	}
	// The gone subscription was removed; the failing one stays.
	if list, _ := k.Store().Devices(bg, "t1", "ana"); len(list) != 2 {
		t.Fatalf("devices after push %d", len(list))
	}
	if r := ana.Do("DELETE", "/notifications/devices/"+id, nil); r.Status != 204 {
		t.Fatalf("delete %d", r.Status)
	}
	// Only failing devices left: retried.
	got, _ := k.Send(bg, "msg.new", notify.To("ana"), comment{Text: "Caio"}, notify.Tenant("t1"))
	k.Flush(t)
	ds, _ := k.Store().Deliveries(bg, got[0].ID)
	if ds[0].Status != notify.DeliveryPending || ds[0].Attempts != 1 {
		t.Fatalf("transient %+v", ds[0])
	}
	// No device at all: failed at once.
	got, _ = k.Send(bg, "msg.new", notify.To("bia"), comment{Text: "Ana"}, notify.Tenant("t1"))
	k.Flush(t)
	ds, _ = k.Store().Deliveries(bg, got[0].ID)
	if ds[0].Status != notify.DeliveryFailed {
		t.Fatalf("no device %+v", ds[0])
	}
	// At most 20 devices per recipient: the least recently seen go.
	for i := range 25 {
		if _, err := k.RegisterDevice(bg, "t1", "caio", "fcm", "t"+strings.Repeat("x", i)); err != nil {
			t.Fatal(err)
		}
		k.Clock.Advance(1)
	}
	if list, _ := k.Store().Devices(bg, "t1", "caio"); len(list) != 20 || list[0].Kind != "fcm" {
		t.Fatalf("device cap %d", len(list))
	}
}
