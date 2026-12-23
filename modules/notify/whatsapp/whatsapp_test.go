package whatsapp_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/whatsapp/v3"
)

func TestDeliver(t *testing.T) {
	var got map[string]any
	var auth, path string
	status, reply := 200, `{"messages":[{"id":"wamid.1"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = nil
		_ = json.Unmarshal(raw, &got)
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	defer srv.Close()
	c, err := whatsapp.New(whatsapp.Config{AccessToken: "secret-token", PhoneNumberID: "1234", BaseURL: srv.URL,
		Templates: map[string]whatsapp.Template{"invoice.paid": {Name: "invoice_paid"}}})
	if err != nil {
		t.Fatal(err)
	}
	m := &notify.Message{Notification: &notify.Notification{Type: "invoice.paid"}, Recipient: notify.Recipient{Phone: "+5511999998888"},
		Locale: "pt-BR", Body: "Ana\n\nBRL 42,00\n"}
	if err := c.Deliver(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	tpl := got["template"].(map[string]any)
	params := tpl["components"].([]any)[0].(map[string]any)["parameters"].([]any)
	if path != "/v21.0/1234/messages" || auth != "Bearer secret-token" || got["to"] != "5511999998888" || tpl["name"] != "invoice_paid" ||
		tpl["language"].(map[string]any)["code"] != "pt_BR" || len(params) != 2 || params[1].(map[string]any)["text"] != "BRL 42,00" {
		t.Fatalf("sent %s %v", path, got)
	}
	for code, permanent := range map[string]bool{`{"error":{"code":132001}}`: true, `{"error":{"code":130429}}`: false, `{"error":{"code":131026}}`: true} {
		status, reply = 400, code
		err := c.Deliver(context.Background(), m)
		if err == nil || notify.IsPermanent(err) != permanent || strings.Contains(err.Error(), "secret-token") {
			t.Errorf("%s: %v", code, err)
		}
	}
	status, reply = 503, `{}`
	if err := c.Deliver(context.Background(), m); err == nil || notify.IsPermanent(err) {
		t.Fatalf("503: %v", err)
	}
	other := *m
	other.Notification = &notify.Notification{Type: "x.y"}
	if err := c.Deliver(context.Background(), &other); !notify.IsPermanent(err) {
		t.Fatalf("no template: %v", err)
	}
	other = *m
	other.Recipient.Phone = "11999998888"
	if err := c.Deliver(context.Background(), &other); !notify.IsPermanent(err) {
		t.Fatalf("bad phone: %v", err)
	}
	for _, cfg := range []whatsapp.Config{{PhoneNumberID: "1"}, {AccessToken: "t", PhoneNumberID: "abc"},
		{AccessToken: "t", PhoneNumberID: "1", Templates: map[string]whatsapp.Template{"a.b": {Name: "Bad Name"}}},
		{AccessToken: "t", PhoneNumberID: "1", APIVersion: "21"}} {
		if _, err := whatsapp.New(cfg); err == nil {
			t.Errorf("%+v accepted", cfg)
		}
	}
}
