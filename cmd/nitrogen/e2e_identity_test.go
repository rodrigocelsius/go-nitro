package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestE2E_InstallIdentity runs new → [install postgresql] → install identity
// (twice) [→ make:scaffold], and requires the generated app to tidy, build, vet and
// test. Without a database the accounts stay in memory.
func TestE2E_InstallIdentity(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e: runs go build on a generated app")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	nitroRoot := filepath.Clean(filepath.Join(cwd, "../.."))
	if _, err := os.Stat(filepath.Join(nitroRoot, "identity", "go.mod")); err != nil {
		t.Skip("cannot locate the go-nitro checkout for --nitro-path")
	}
	for _, db := range []string{"postgresql", ""} {
		name := db
		if name == "" {
			name = "memory"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			t.Cleanup(func() { _ = os.Chdir(cwd) })
			if err := os.Chdir(root); err != nil {
				t.Fatal(err)
			}
			cmdNew([]string{"shop", "--module", "example.com/shop", "--nitro-path", nitroRoot})
			if err := os.Chdir(filepath.Join(root, "shop")); err != nil {
				t.Fatal(err)
			}
			if db != "" {
				cmdInstall([]string{db})
			}
			cmdInstall([]string{"identity"})
			cmdInstall([]string{"identity"}) // idempotent
			if db == "" {
				// A Resource behind the default session middleware. (Postgres
				// scaffold tests run their migration on SQLite: a separate issue.)
				cmdMakeScaffold([]string{"Product", "name:string", "--resource"})
			}

			for _, args := range [][]string{
				{"mod", "tidy"},
				{"build", "./..."},
				{"vet", "./..."},
				{"test", "-count=1", "./..."},
			} {
				cmd := exec.Command("go", args...)
				cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off", "NITRO_OTEL=0", "NITRO_DB_QUIET=1")
				if out, err := cmd.CombinedOutput(); err != nil {
					main, _ := os.ReadFile("cmd/server/main.go")
					stub, _ := os.ReadFile("internal/auth/identity.go")
					t.Fatalf("go %v: %v\n%s\n--- main.go\n%s\n--- identity.go\n%s", args, err, out, main, stub)
				}
			}
			main := read(t, "cmd/server/main.go")
			call := "auth.SetupIdentity(app, cfg)"
			if db != "" {
				call = "auth.SetupIdentity(app, cfg, db)"
			}
			if strings.Count(main, "auth.SetupIdentity(") != 1 || !strings.Contains(main, call) {
				t.Errorf("main.go wiring (want one %s):\n%s", call, main)
			}
			if strings.Index(main, "auth.SetupIdentity(") > strings.Index(main, "handler.Register") {
				t.Error("identity must be set up before the routes (default Resource middleware)")
			}
			stub := read(t, "internal/auth/identity.go")
			if (db != "") != strings.Contains(stub, "sqlstore.Migrate") {
				t.Errorf("store in identity.go:\n%s", stub)
			}
			if cfg := read(t, "internal/config/config.go"); strings.Count(cfg, "identity.Config") != 1 {
				t.Errorf("config:\n%s", cfg)
			}
			env, example := read(t, ".env"), read(t, ".env.example")
			if strings.Count(env, "IDENTITY_SECRET=") != 1 || len(envValue(env, "IDENTITY_SECRET")) < 32 {
				t.Errorf(".env secret:\n%s", env)
			}
			if envValue(example, "IDENTITY_SECRET") != "" {
				t.Error(".env.example must not carry the secret")
			}
			gomod := read(t, "go.mod")
			for _, m := range []string{"go-nitro/modules/identity/v3 =>", "go-nitro/modules/identity/v3 v"} {
				if strings.Count(gomod, m) != 1 {
					t.Errorf("go.mod %q:\n%s", m, gomod)
				}
			}
			have := map[string]bool{}
			for _, r := range scanProjectRoutes(".") {
				have[r.method+" "+r.path] = true
			}
			want := []string{"POST /auth/login", "POST /auth/mfa/totp", "GET /admin/accounts"}
			if db == "" {
				want = append(want, "GET /products")
			}
			for _, want := range want {
				if !have[want] {
					t.Errorf("nitrogen routes misses %s", want)
				}
			}
		})
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func envValue(env, key string) string {
	for _, line := range strings.Split(env, "\n") {
		if v, ok := strings.CutPrefix(line, key+"="); ok {
			return v
		}
	}
	return ""
}
