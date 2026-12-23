package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestE2E_InstallWebhooks runs new → [install postgresql → install identity]
// → install webhooks (twice), and requires the generated app to tidy,
// build, vet and test. Without them the messages stay in memory and the
// management API is not mounted.
func TestE2E_InstallWebhooks(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e: runs go build on a generated app")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	nitroRoot := filepath.Clean(filepath.Join(cwd, "../.."))
	if _, err := os.Stat(filepath.Join(nitroRoot, "webhooks", "go.mod")); err != nil {
		t.Skip("cannot locate the go-nitro checkout for --nitro-path")
	}
	for _, full := range []bool{true, false} {
		name := "memory"
		if full {
			name = "postgresql+identity"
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
			if full {
				cmdInstall([]string{"postgresql"})
				cmdInstall([]string{"identity"})
			}
			cmdInstall([]string{"webhooks"})
			cmdInstall([]string{"webhooks"}) // idempotent

			for _, args := range [][]string{
				{"mod", "tidy"},
				{"build", "-o", os.DevNull, "./cmd/server"},
				{"vet", "./..."},
				{"test", "-count=1", "./..."},
			} {
				cmd := exec.Command("go", args...)
				cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off", "NITRO_OTEL=0", "NITRO_DB_QUIET=1")
				if out, err := cmd.CombinedOutput(); err != nil {
					main, _ := os.ReadFile("cmd/server/main.go")
					stub, _ := os.ReadFile("internal/webhooks/setup.go")
					t.Fatalf("go %v: %v\n%s\n--- main.go\n%s\n--- setup.go\n%s", args, err, out, main, stub)
				}
			}
			main := read(t, "cmd/server/main.go")
			call := "webhooks.Setup(app, cfg)"
			if full {
				call = "webhooks.Setup(app, cfg, db, id.Middleware())"
			}
			if strings.Count(main, "webhooks.Setup(") != 1 || !strings.Contains(main, call) {
				t.Errorf("main.go wiring (want one %s):\n%s", call, main)
			}
			setup := read(t, "internal/webhooks/setup.go")
			if full != strings.Contains(setup, "sqlstore.Migrate") || full != strings.Contains(setup, "\twh.Mount(app, \"/webhooks\"") {
				t.Errorf("setup.go:\n%s", setup)
			}
			if cfg := read(t, "internal/config/config.go"); strings.Count(cfg, "webhooks.Config") != 1 {
				t.Errorf("config:\n%s", cfg)
			}
			env, example := read(t, ".env"), read(t, ".env.example")
			if strings.Count(env, "WEBHOOKS_SECRET=") != 1 || len(envValue(env, "WEBHOOKS_SECRET")) < 32 {
				t.Errorf(".env secret:\n%s", env)
			}
			if envValue(example, "WEBHOOKS_SECRET") != "" || envValue(example, "WEBHOOKS_DEVELOPMENT") != "false" {
				t.Errorf(".env.example:\n%s", example)
			}
			gomod := read(t, "go.mod")
			for _, m := range []string{"go-nitro/modules/webhooks/v3 =>", "go-nitro/modules/webhooks/v3 v"} {
				if strings.Count(gomod, m) != 1 {
					t.Errorf("go.mod %q:\n%s", m, gomod)
				}
			}
			have := map[string]bool{}
			for _, r := range scanProjectRoutes(".") {
				have[r.method+" "+r.path] = true
			}
			if full != have["GET /webhooks/endpoints"] || full != have["POST /webhooks/messages/:id/resend"] {
				t.Errorf("nitrogen routes: webhooks API mounted=%v, want %v", have["GET /webhooks/endpoints"], full)
			}
			if full {
				if roles := read(t, "internal/auth/roles.go"); strings.Count(roles, `authz.Resource("webhooks", "read", "manage")`) != 1 {
					t.Errorf("roles.go:\n%s", roles)
				}
			}
		})
	}
}
