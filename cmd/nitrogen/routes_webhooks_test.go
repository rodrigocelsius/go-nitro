package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestWebhooksRouteTable fails when webhooks gains or loses a route that the
// static table (nitrogen routes/openapi) does not know.
func TestWebhooksRouteTable(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "modules", "webhooks", "http.go"))
	if err != nil {
		t.Fatalf("webhooks sources not found: %v", err)
	}
	re := regexp.MustCompile(`(?m)^\s*g\.(Get|Post|Put|Patch|Delete)\("([^"]+)"`)
	var got [][2]string
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		got = append(got, [2]string{map[string]string{"Get": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH", "Delete": "DELETE"}[m[1]], m[2]})
	}
	if !slices.Equal(got, webhooksRoutes) {
		t.Errorf("webhooks/http.go routes changed:\n got  %v\n want %v", got, webhooksRoutes)
	}
}

func TestScanWebhooksMount(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		// Aliased import, built by New, in the same file as identity's Mount.
		"setup.go": `package hooks

import (
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
	nitrowh "github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
)

func Setup(app *nitro.App, id *identity.Identity) {
	id.Mount(app, "/auth")
	wh, _ := nitrowh.New(nitrowh.Config{})
	wh.Mount(app, "/webhooks/")
}
`,
		// Typed parameter, default package name.
		"typed.go": `package hooks

import (
	nitro "github.com/rodrigocelsius/go-nitro/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
)

func Mount(app *nitro.App, hooks *webhooks.Webhooks) {
	hooks.Mount(app, "/api/hooks")
}
`,
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	have := map[string]bool{}
	for _, r := range scanProjectRoutes(dir) {
		have[r.method+" "+r.path] = true
	}
	for _, want := range []string{"GET /webhooks/endpoints", "POST /webhooks/messages/:id/resend", "GET /api/hooks/event-types",
		"POST /auth/login"} {
		if !have[want] {
			t.Errorf("missing %s", want)
		}
	}
	for _, bad := range []string{"POST /webhooks/login", "GET /auth/endpoints", "GET /webhooks//endpoints"} {
		if have[bad] {
			t.Errorf("unexpected %s", bad)
		}
	}
}

// TestNotifyRouteTable fails when notify's Mount gains or loses a route.
func TestNotifyRouteTable(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "modules", "notify", "http.go"))
	if err != nil {
		t.Fatalf("notify sources not found: %v", err)
	}
	re := regexp.MustCompile(`(?m)^\s*(?:g|pub)\.(Get|Post|Put|Patch|Delete)\("([^"]+)"`)
	var got [][2]string
	for _, m := range re.FindAllStringSubmatch(string(b), -1) {
		got = append(got, [2]string{strings.ToUpper(m[1]), m[2]})
	}
	if !slices.Equal(got, notifyRoutes) {
		t.Errorf("notify/http.go routes changed:\n got  %v\n want %v", got, notifyRoutes)
	}
}

func TestScanNotifyMount(t *testing.T) {
	dir := t.TempDir()
	src := `package notifications

import (
	nitro "github.com/rodrigocelsius/go-nitro/v3"
	nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

func Setup(app *nitro.App) {
	n, _ := nitronotify.New(nitronotify.Config{})
	n.Mount(app, "/notifications", nitronotify.RecipientOf(nil))
}
`
	if err := os.WriteFile(filepath.Join(dir, "setup.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, r := range scanProjectRoutes(dir) {
		have[r.method+" "+r.path] = true
	}
	for _, want := range []string{"GET /notifications", "GET /notifications/stream", "POST /notifications/unsubscribe", "DELETE /notifications/:id"} {
		if !have[want] {
			t.Errorf("missing %s in %v", want, have)
		}
	}
}
