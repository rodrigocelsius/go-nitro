package twilio_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/rodrigocelsius/go-nitro/modules/notify/twilio/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

// Fake identifiers, built at run time so they do not look like leaked
// credentials to secret scanners.
var (
	hex32 = strings.Repeat("0123456789abcdef", 2)
	sid   = "AC" + hex32
	msid  = "MG" + hex32
)

type fake struct {
	*httptest.Server
	mu    sync.Mutex
	forms []url.Values
	auth  []string
	reply func(to string) (int, string)
}

func newFake(t *testing.T) *fake {
	f := &fake{reply: func(string) (int, string) { return 201, `{"sid":"SM1"}` }}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2010-04-01/Accounts/"+sid+"/Messages.json" || r.Method != "POST" {
			w.WriteHeader(404)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(raw))
		u, p, _ := r.BasicAuth()
		f.mu.Lock()
		f.forms = append(f.forms, form)
		f.auth = append(f.auth, u+":"+p)
		f.mu.Unlock()
		st, body := f.reply(form.Get("To"))
		w.WriteHeader(st)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(f.Close)
	return f
}

func msg(phone, body string) *notify.Message {
	return &notify.Message{ID: "d1", Notification: &notify.Notification{}, Recipient: notify.Recipient{Phone: phone}, Body: body}
}

func TestDeliver(t *testing.T) {
	f := newFake(t)
	c, err := twilio.New(twilio.Config{AccountSID: sid, AuthToken: "tok", From: "+15005550006", BaseURL: f.URL})
	if err != nil {
		t.Fatal(err)
	}
	if c.Name() != notify.SMS {
		t.Fatal(c.Name())
	}
	if err := c.Deliver(context.Background(), msg("+5511999998888", "Code 123")); err != nil {
		t.Fatal(err)
	}
	if f.forms[0].Get("To") != "+5511999998888" || f.forms[0].Get("From") != "+15005550006" || f.forms[0].Get("Body") != "Code 123" || f.auth[0] != sid+":tok" {
		t.Fatalf("sent %v %v", f.forms, f.auth)
	}
	long := strings.Repeat("é", 2000)
	_ = c.Deliver(context.Background(), msg("+5511999998888", long))
	if n := len([]rune(f.forms[1].Get("Body"))); n != 1600 {
		t.Fatalf("long body %d runes", n)
	}
	f.reply = func(to string) (int, string) {
		switch to {
		case "+5511000000001":
			return 400, `{"code":21211,"message":"invalid"}`
		case "+5511000000002":
			return 503, `{}`
		case "+5511000000003":
			return 429, `{"code":20429}`
		}
		return 400, `{"code":12345}`
	}
	cases := map[string]bool{"+5511000000001": true, "+5511000000002": false, "+5511000000003": false, "+5511000000004": true}
	for to, permanent := range cases {
		err := c.Deliver(context.Background(), msg(to, "x"))
		if err == nil || notify.IsPermanent(err) != permanent || strings.Contains(err.Error(), "tok") {
			t.Errorf("%s: %v", to, err)
		}
	}
	for _, bad := range []string{"", "11999998888", "+0123", "+55 11 99999"} {
		if err := c.Deliver(context.Background(), msg(bad, "x")); !notify.IsPermanent(err) {
			t.Errorf("phone %q: %v", bad, err)
		}
	}
}

func TestConfig(t *testing.T) {
	for _, cfg := range []twilio.Config{
		{AccountSID: "x", AuthToken: "t", From: "+15005550006"},
		{AccountSID: sid, From: "+15005550006"},
		{AccountSID: sid, AuthToken: "t"},
		{AccountSID: sid, AuthToken: "t", MessagingServiceSID: "MGbad"},
	} {
		if _, err := twilio.New(cfg); err == nil {
			t.Errorf("%+v accepted", cfg)
		}
	}
	f := newFake(t)
	c, err := twilio.New(twilio.Config{AccountSID: sid, AuthToken: "t", MessagingServiceSID: msid, BaseURL: f.URL})
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Deliver(context.Background(), msg("+5511999998888", "x"))
	if f.forms[0].Get("MessagingServiceSid") == "" || f.forms[0].Get("From") != "" {
		t.Fatalf("service %v", f.forms[0])
	}
}
