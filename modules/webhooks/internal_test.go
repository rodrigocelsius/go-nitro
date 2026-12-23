package webhooks

import (
	"strings"
	"testing"
	"time"
)

func TestWaitJitter(t *testing.T) {
	w, err := New(Config{Secret: strings.Repeat("s", 32)})
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range []float64{-1, -0.5, 0, 0.5, 0.999} {
		w.jitter = func() float64 { return j }
		for n, step := range DefaultSchedule {
			got := w.wait(n+1, 0)
			lo, hi := time.Duration(float64(step)*0.8), time.Duration(float64(step)*1.2)
			if got < lo || got > min(hi, 10*time.Hour) {
				t.Fatalf("jitter %v step %v: %v", j, step, got)
			}
		}
	}
	w.jitter = func() float64 { return 0 }
	if got := w.wait(1, time.Hour); got != time.Hour {
		t.Fatalf("Retry-After: %v", got)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"": 0, "0": 0, "-5": 0, "x": 0, "30": 30 * time.Second,
		now.Add(90 * time.Second).Format(time.RFC1123): 90 * time.Second,
		now.Add(-time.Hour).Format(time.RFC1123):       0,
	} {
		if got := parseRetryAfter(strings.Replace(v, "UTC", "GMT", 1), now); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}

func TestSealer(t *testing.T) {
	s, _ := newSealer(strings.Repeat("a", 32))
	other, _ := newSealer(strings.Repeat("b", 32))
	sealed := s.seal("whsec_x", "ep1")
	if got, err := s.open(sealed, "ep1"); err != nil || got != "whsec_x" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := s.open(sealed, "ep2"); err == nil {
		t.Fatal("opened with another endpoint id")
	}
	if _, err := other.open(sealed, "ep1"); err == nil {
		t.Fatal("opened with another master secret")
	}
	for _, bad := range []string{"", "v1.", "v1.!!", "v2.abc", sealed[:len(sealed)-2]} {
		if _, err := s.open(bad, "ep1"); err == nil {
			t.Errorf("%q opened", bad)
		}
	}
	if a, b := s.seal("x", "ep1"), s.seal("x", "ep1"); a == b {
		t.Fatal("nonce reused")
	}
}
