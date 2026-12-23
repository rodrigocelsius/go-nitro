package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestIdentityRouteTables fails when identity gains or loses a route that
// the static tables (nitrogen routes/openapi) do not know.
func TestIdentityRouteTables(t *testing.T) {
	root := filepath.Join("..", "..", "modules", "identity")
	re := regexp.MustCompile(`(?m)^\s*g\.(Get|Post|Put|Patch|Delete)\("([^"]+)"`)
	for file, table := range map[string][][2]string{"http.go+orgs_http.go": identityRoutes, "admin.go": identityAdminRoutes} {
		var got [][2]string
		for _, f := range strings.Split(file, "+") {
			b, err := os.ReadFile(filepath.Join(root, f))
			if err != nil {
				t.Fatalf("identity sources not found: %v", err)
			}
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				got = append(got, [2]string{map[string]string{"Get": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH", "Delete": "DELETE"}[m[1]], m[2]})
			}
		}
		if !slices.Equal(got, table) {
			t.Errorf("%s routes changed:\n got  %v\n want %v", file, got, table)
		}
	}
}

func TestScanIdentityMount(t *testing.T) {
	dir := t.TempDir()
	src := `package auth

import (
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

func Setup(app *nitro.App, id *identity.Identity) {
	id.Mount(app, "/auth/")
	id.MountAdmin(app, "/admin", "users.manage")
	other.Mount(app, "/x") // same file: still identity's form, fine
}
`
	if err := os.WriteFile(filepath.Join(dir, "auth.go"), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	// Without the identity import, Mount means something else.
	if err := os.WriteFile(filepath.Join(dir, "other.go"), []byte("package x\nfunc f() { fs.Mount(app, \"/files\") }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, r := range scanProjectRoutes(dir) {
		have[r.method+" "+r.path] = true
		if r.file == "" || r.line == 0 {
			t.Errorf("%s %s without position", r.method, r.path)
		}
	}
	for _, want := range []string{"POST /auth/login", "POST /auth/login/mfa", "GET /auth/me", "DELETE /auth/sessions/:id",
		"GET /.well-known/jwks.json", "GET /admin/accounts/:id", "DELETE /admin/accounts/:id/roles/:role"} {
		if !have[want] {
			t.Errorf("missing %s", want)
		}
	}
	for _, bad := range []string{"POST /auth//login", "GET /files/me", "POST /files/register"} {
		if have[bad] {
			t.Errorf("unexpected %s", bad)
		}
	}
}
