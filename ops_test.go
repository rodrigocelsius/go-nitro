package nitro

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBearerTokenValid(t *testing.T) {
	if !BearerTokenValid("Bearer abc", "abc") || BearerTokenValid("Bearer abd", "abc") ||
		BearerTokenValid("", "") || BearerTokenValid("Bearer ", "") {
		t.Fatal("token")
	}
}

func TestFormatMetrics(t *testing.T) {
	s := FormatMetrics([]Metric{{"b_total", "counter", "B", 2}, {"a", "gauge", "A", 1.5}})
	if !strings.HasPrefix(s, "# HELP a A\n# TYPE a gauge\na 1.5\n# HELP b_total B\n") {
		t.Fatalf("%q", s)
	}
}

func TestProbe(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer bad.Close()
	if probe(ok.URL) != 0 || probe(bad.URL) != 1 || probe("http://127.0.0.1:1/x") != 1 {
		t.Fatal("probe")
	}
}

func TestSealer(t *testing.T) {
	s, err := NewSealer(strings.Repeat("s", 32), "app", "app:totp")
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.Seal([]byte("seed"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Open(v); err != nil || string(got) != "seed" {
		t.Fatalf("%q %v", got, err)
	}
	other, _ := NewSealer(strings.Repeat("s", 32), "app", "app:other")
	if _, err := other.Open(v); err != ErrSealedValue {
		t.Fatal("another purpose opened the value")
	}
	if _, err := NewSealer("short", "", ""); err == nil {
		t.Fatal("short secret accepted")
	}
	if _, err := s.Open("!!"); err != ErrSealedValue {
		t.Fatal("garbage opened")
	}
}

func TestPrometheusWithToken(t *testing.T) {
	app := New(Config{DisableTelemetry: true})
	app.PrometheusWithToken("tk")
	if r, err := app.Test("GET", "/metrics", nil); err != nil || r.StatusCode() != 404 {
		t.Fatalf("without token: %v %v", r.StatusCode(), err)
	}
	r, err := app.TestWithHeaders("GET", "/metrics", nil, map[string]string{"Authorization": "Bearer tk"})
	if err != nil || r.StatusCode() != 200 || !strings.Contains(string(r.Body()), "nitro_requests_total") {
		t.Fatalf("with token: %v %v %s", r.StatusCode(), err, r.Body())
	}
	empty := New(Config{DisableTelemetry: true})
	empty.PrometheusWithToken("")
	if r, _ := empty.Test("GET", "/metrics", nil); r.StatusCode() != 404 {
		t.Fatal("empty token registered the route")
	}
}
