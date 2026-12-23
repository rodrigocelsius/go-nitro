package identity_test

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/identitytest"
)

func hibpServer(t *testing.T, breached map[string]int) (*httptest.Server, *atomic.Value) {
	t.Helper()
	var last atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last.Store(r.URL.Path + " " + r.Header.Get("Add-Padding"))
		prefix := strings.TrimPrefix(r.URL.Path, "/range/")
		fmt.Fprintln(w, "0000000000000000000000000000000000A:0") // padding
		for pw, n := range breached {
			sum := sha1.Sum([]byte(pw))
			h := strings.ToUpper(hex.EncodeToString(sum[:]))
			if h[:5] == prefix {
				fmt.Fprintf(w, "%s:%d\r\n", strings.ToLower(h[5:]), n)
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &last
}

func TestHIBP(t *testing.T) {
	ctx := context.Background()
	srv, last := hibpServer(t, map[string]int{"correct horse battery": 3, "rarely seen password": 1, "padded password!": 0})
	check := identity.HIBP(identity.HIBPURL(srv.URL))

	if hit, err := check(ctx, "correct horse battery"); err != nil || !hit {
		t.Fatalf("breached = %v %v", hit, err)
	}
	// Only the 5-character prefix leaves the process, with padding asked.
	sum := sha1.Sum([]byte("correct horse battery"))
	want := "/range/" + strings.ToUpper(hex.EncodeToString(sum[:]))[:5] + " true"
	if got := last.Load(); got != want {
		t.Fatalf("request = %q, want %q", got, want)
	}
	if hit, _ := check(ctx, "a fresh unique password 42"); hit {
		t.Fatal("unknown password reported")
	}
	if hit, _ := check(ctx, "padded password!"); hit {
		t.Fatal("padding row (count 0) reported")
	}
	if hit, _ := identity.HIBP(identity.HIBPURL(srv.URL), identity.HIBPMinCount(2))(ctx, "rarely seen password"); hit {
		t.Fatal("below MinCount reported")
	}

	// Unreachable: fail open by default, closed on request.
	down := identity.HIBPURL("http://127.0.0.1:1")
	if hit, err := identity.HIBP(down, identity.HIBPTimeout(time.Second))(ctx, "x"); hit || err == nil {
		t.Fatalf("down, open: %v %v", hit, err)
	}
	if _, err := identity.HIBP(down, identity.HIBPFailClosed())(ctx, "x"); !errors.Is(err, identity.ErrBreachCheckUnavailable) {
		t.Fatalf("down, closed: %v", err)
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(300 * time.Millisecond) }))
	defer slow.Close()
	start := time.Now()
	if _, err := identity.HIBP(identity.HIBPURL(slow.URL), identity.HIBPTimeout(50*time.Millisecond))(ctx, "x"); err == nil || time.Since(start) > 250*time.Millisecond {
		t.Fatalf("timeout: %v after %v", err, time.Since(start))
	}
}

func TestHIBPInPolicy(t *testing.T) {
	ctx := context.Background()
	srv, _ := hibpServer(t, map[string]int{"correct horse battery": 3})
	k := identitytest.New(t, identity.Config{Password: identity.PasswordPolicy{Breached: identity.HIBP(identity.HIBPURL(srv.URL))}})
	err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: "correct horse battery"}, identity.Meta{})
	if !errors.Is(err, identity.ErrWeakPassword) {
		t.Fatalf("breached password accepted: %v", err)
	}
	if err := k.ID.Register(ctx, identity.RegisterInput{Email: "ana@example.com", Password: "another good passphrase"}, identity.Meta{}); err != nil {
		t.Fatal(err)
	}
	closed := identitytest.New(t, identity.Config{Password: identity.PasswordPolicy{Breached: identity.HIBP(identity.HIBPURL("http://127.0.0.1:1"), identity.HIBPFailClosed())}})
	if err := closed.ID.Register(ctx, identity.RegisterInput{Email: "bia@example.com", Password: "another good passphrase"}, identity.Meta{}); !errors.Is(err, identity.ErrWeakPassword) {
		t.Fatalf("fail-closed accepted while down: %v", err)
	}
	// Config.HIBP wires the default check.
	t.Setenv("IDENTITY_SECRET", identitytest.Secret)
	t.Setenv("IDENTITY_HIBP", "true")
	cfg, err := identity.ConfigFromEnv()
	if err != nil || !cfg.HIBP {
		t.Fatalf("env: %v %v", cfg.HIBP, err)
	}
	if _, err := identity.New(cfg); err != nil {
		t.Fatal(err)
	}
}
