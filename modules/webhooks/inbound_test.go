package webhooks_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	nitro "github.com/rodrigocelsius/go-nitro/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/webhookstest"
)

func post(t *testing.T, url string, body []byte, headers map[string]string) int {
	t.Helper()
	req, _ := http.NewRequest("POST", url, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func signed(secret, id string, at time.Time, body []byte) map[string]string {
	key, _ := signature.ParseSecret(secret)
	return map[string]string{
		signature.HeaderID:        id,
		signature.HeaderTimestamp: strconv.FormatInt(at.Unix(), 10),
		signature.HeaderSignature: signature.Sign(key, id, at, body),
	}
}

func TestVerifyStandard(t *testing.T) {
	clock := webhookstest.NewClock()
	cur, old := signature.NewSecret(), signature.NewSecret()
	got := 0
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	app.Post("/in", func(c *nitro.Ctx) error { got++; return c.NoContent() },
		webhooks.VerifyStandard(cur, webhooks.AlsoSecrets(old), webhooks.VerifyClock(clock.Now), webhooks.MaxBody(1024)))
	url := webhookstest.Serve(t, app) + "/in"
	body := []byte(`{"type":"invoice.paid"}`)
	now := clock.Now()

	if s := post(t, url, body, signed(cur, "msg_1", now, body)); s != 204 {
		t.Fatalf("valid: %d", s)
	}
	if s := post(t, url, body, signed(cur, "msg_1", now, body)); s != 409 {
		t.Fatalf("replayed: %d", s)
	}
	if s := post(t, url, body, signed(old, "msg_2", now, body)); s != 204 {
		t.Fatalf("previous secret: %d", s)
	}
	if s := post(t, url, body, signed(cur, "msg_3", now.Add(-6*time.Minute), body)); s != 401 {
		t.Fatalf("old timestamp: %d", s)
	}
	h := signed(cur, "msg_4", now, body)
	if s := post(t, url, []byte(`{"type":"invoice.paid","x":1}`), h); s != 401 {
		t.Fatalf("tampered body: %d", s)
	}
	// A refused request does not burn its id.
	if s := post(t, url, body, h); s != 204 {
		t.Fatalf("id after a refused try: %d", s)
	}
	if s := post(t, url, body, signed(signature.NewSecret(), "msg_5", now, body)); s != 401 {
		t.Fatalf("other secret: %d", s)
	}
	if s := post(t, url, body, nil); s != 401 {
		t.Fatalf("no headers: %d", s)
	}
	big := bytes.Repeat([]byte("a"), 2048)
	if s := post(t, url, big, signed(cur, "msg_6", now, big)); s != 413 {
		t.Fatalf("big body: %d", s)
	}
	// Ids are forgotten after twice the tolerance.
	clock.Advance(11 * time.Minute)
	if s := post(t, url, body, signed(cur, "msg_1", clock.Now(), body)); s != 204 {
		t.Fatalf("id after expiry: %d", s)
	}
	if got != 4 {
		t.Fatalf("handler ran %d times, want 4", got)
	}
}

// TestVerifyStandardEndToEnd checks a receiver built with VerifyStandard
// accepts what the dispatcher sends, and refuses a replay of it.
func TestVerifyStandardEndToEnd(t *testing.T) {
	k := kit(t, webhooks.Config{})
	var bodies [][]byte
	var captured map[string]string
	var verify nitro.Handler
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	app.Post("/in", func(c *nitro.Ctx) error { bodies = append(bodies, bytes.Clone(c.Body())); return c.NoContent() },
		func(c *nitro.Ctx) error {
			captured = map[string]string{}
			for _, h := range []string{signature.HeaderID, signature.HeaderTimestamp, signature.HeaderSignature} {
				captured[h] = strings.Clone(c.Header(h))
			}
			return verify(c)
		})
	url := webhookstest.Serve(t, app) + "/in"
	ep := endpoint(t, k, "t1", url)
	verify = webhooks.VerifyStandard(ep.Secret, webhooks.VerifyClock(k.Clock.Now), webhooks.RememberIn(k.Store))
	publish(t, k, "t1", "invoice.paid", map[string]string{"id": "inv_1"})
	flush(t, k)
	if len(bodies) != 1 || !strings.Contains(string(bodies[0]), "inv_1") {
		t.Fatalf("receiver got %d", len(bodies))
	}
	if s := post(t, url, bodies[0], captured); s != 409 {
		t.Fatalf("replay: %d", s)
	}
}

func TestVerifyHMAC(t *testing.T) {
	const secret = "gh-secret"
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	ok := func(c *nitro.Ctx) error { return c.NoContent() }
	app.Post("/gh", ok, webhooks.VerifyHMAC("X-Hub-Signature-256", "sha256=", secret, webhooks.ReplayHeader("X-GitHub-Delivery")))
	app.Post("/shop", ok, webhooks.VerifyHMAC("X-Shopify-Hmac-Sha256", "", secret))
	base := webhookstest.Serve(t, app)
	body := []byte(`{"action":"opened"}`)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	sum := m.Sum(nil)
	gh := map[string]string{"X-Hub-Signature-256": "sha256=" + hex.EncodeToString(sum), "X-GitHub-Delivery": "d-1"}
	if s := post(t, base+"/gh", body, gh); s != 204 {
		t.Fatalf("github: %d", s)
	}
	if s := post(t, base+"/gh", body, gh); s != 409 {
		t.Fatalf("github replay: %d", s)
	}
	gh["X-GitHub-Delivery"] = "d-2"
	if s := post(t, base+"/gh", []byte(`{"action":"closed"}`), gh); s != 401 {
		t.Fatalf("github tampered: %d", s)
	}
	gh["X-Hub-Signature-256"] = hex.EncodeToString(sum)
	if s := post(t, base+"/gh", body, gh); s != 401 {
		t.Fatalf("github without prefix: %d", s)
	}
	if s := post(t, base+"/shop", body, map[string]string{"X-Shopify-Hmac-Sha256": base64.StdEncoding.EncodeToString(sum)}); s != 204 {
		t.Fatalf("base64: %d", s)
	}
	if s := post(t, base+"/shop", body, map[string]string{"X-Shopify-Hmac-Sha256": strings.Repeat("A", 44)}); s != 401 {
		t.Fatalf("base64 wrong: %d", s)
	}
	for _, bad := range []func(){
		func() { webhooks.VerifyHMAC("", "", secret) },
		func() { webhooks.VerifyHMAC("X", "", "") },
		func() { webhooks.VerifyStandard("whsec_not base64!") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("expected a panic")
				}
			}()
			bad()
		}()
	}
}

func TestEd25519EndToEnd(t *testing.T) {
	sk, pk := signature.NewSigningKey()
	k := kit(t, webhooks.Config{SigningKey: sk})
	if k.WH.PublicKey() != pk {
		t.Fatalf("PublicKey = %q", k.WH.PublicKey())
	}
	got := 0
	app := nitro.New(nitro.Config{DisableTelemetry: true})
	app.Post("/in", func(c *nitro.Ctx) error { got++; return c.NoContent() },
		webhooks.VerifyStandardKey(pk, webhooks.VerifyClock(k.Clock.Now)))
	url := webhookstest.Serve(t, app) + "/in"
	ep := endpoint(t, k, "t1", url)
	publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	if got != 1 {
		t.Fatalf("v1a receiver got %d", got)
	}
	// The HMAC signature is still there for receivers using the secret.
	rcv := webhookstest.NewReceiver(t)
	if _, err := k.WH.UpdateEndpoint(ctx, "t1", ep.ID, webhooks.EndpointPatch{URL: &rcv.URL}); err != nil {
		t.Fatal(err)
	}
	publish(t, k, "t1", "invoice.paid", nil)
	flush(t, k)
	rcv.Verify(t, ep.Secret)
	if sigs := strings.Fields(rcv.Requests()[0].Signature()); len(sigs) != 2 || !strings.HasPrefix(sigs[1], "v1a,") {
		t.Fatalf("signatures %v", sigs)
	}
	if _, err := webhooks.New(webhooks.Config{Secret: webhookstest.Secret, SigningKey: "whsk_bad"}); err == nil {
		t.Fatal("bad signing key accepted")
	}
	c := api(t, k)
	if r := c.Do("GET", "/webhooks/event-types", nil, as("t1", "viewer")...); r.Str("public_key") != pk {
		t.Fatalf("event-types: %s", r.Raw)
	}
}
