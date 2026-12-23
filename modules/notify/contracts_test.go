package notify

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestConfigDefaults(t *testing.T) {
	c := Config{Secret: strings.Repeat("s", 32), AppURL: "https://app.example.com/"}
	if err := c.defaults(); err != nil {
		t.Fatal(err)
	}
	if c.Workers != 4 || c.DefaultLocale != "en" || c.Jitter != 0.2 || c.RateLimit != 20 || c.RateWindow != time.Hour ||
		c.Lease != c.Timeout+30*time.Second || c.AppURL != "https://app.example.com" || len(c.schedule) != len(DefaultSchedule) {
		t.Fatalf("defaults %+v", c)
	}
	for _, bad := range []Config{{Secret: "short"}, {Secret: strings.Repeat("s", 32), Schedule: []string{"soon"}},
		{Secret: strings.Repeat("s", 32), Jitter: 0.9}} {
		if err := bad.defaults(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	c = Config{Secret: strings.Repeat("s", 32), Schedule: []string{"1s", " 2m"}, Jitter: -1}
	if err := c.defaults(); err != nil || len(c.schedule) != 2 || c.schedule[1] != 2*time.Minute || c.Jitter != 0 {
		t.Fatalf("custom %+v %v", c, err)
	}
}

func TestPermanent(t *testing.T) {
	base := errors.New("mailbox does not exist")
	p := Permanent(base)
	if !IsPermanent(p) || !errors.Is(p, base) || IsPermanent(base) || Permanent(nil) != nil {
		t.Fatal("Permanent")
	}
	if wrapped := errors.Join(errors.New("ctx"), p); !IsPermanent(wrapped) {
		t.Fatal("wrapped Permanent")
	}
}

func TestChannelExternal(t *testing.T) {
	for c, want := range map[ChannelName]bool{Mail: true, Chat: true, SMS: true, Push: true, WhatsApp: true, InApp: false, Log: false, Webhook: false} {
		if c.External() != want {
			t.Errorf("%s.External() = %v", c, !want)
		}
	}
	if !ErrNotFound.Is(&Error{Code: "NOT_FOUND"}) || ErrNotFound.StatusCode() != 404 {
		t.Fatal("Error")
	}
}
