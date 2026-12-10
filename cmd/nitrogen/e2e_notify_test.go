package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestE2E_InstallNotify runs new → [install postgresql → install identity]
// → install notify (twice) → make:notification, and requires the generated
// app to tidy, build, vet and test.
func TestE2E_InstallNotify(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e: runs go build on a generated app")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	nitroRoot := filepath.Clean(filepath.Join(cwd, "../.."))
	if _, err := os.Stat(filepath.Join(nitroRoot, "notify", "go.mod")); err != nil {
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
			cmdInstall([]string{"notify"})
			cmdInstall([]string{"notify"}) // idempotent
			cmdMakeNotification([]string{"order.shipped", "--mail", "--inapp", "--chat", "--category", "orders"})
			cmdMakeNotification([]string{"order.shipped"}) // already declared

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
					stub, _ := os.ReadFile("internal/notify/setup.go")
					t.Fatalf("go %v: %v\n%s\n--- main.go\n%s\n--- setup.go\n%s", args, err, out, main, stub)
				}
			}
			main := read(t, "cmd/server/main.go")
			call := "notify.Setup(app, cfg)"
			if full {
				call = "notify.Setup(app, cfg, db, id.Middleware())"
			}
			if strings.Count(main, "notify.Setup(") != 1 || !strings.Contains(main, call) {
				t.Errorf("main.go wiring (want one %s):\n%s", call, main)
			}
			setup := read(t, "internal/notify/setup.go")
			if full != strings.Contains(setup, "sqlstore.Migrate") || full != strings.Contains(setup, "\tn.Mount(app, \"/notifications\"") {
				t.Errorf("setup.go:\n%s", setup)
			}
			types := read(t, "internal/notify/types.go")
			if strings.Count(types, `nitronotify.Type("order.shipped", nitronotify.Category("orders"), nitronotify.Channels(nitronotify.Mail, nitronotify.InApp, nitronotify.Chat)`) != 1 ||
				full != strings.Contains(types, `"auth.message"`) {
				t.Errorf("types.go:\n%s", types)
			}
			for _, f := range []string{"mail.subject.txt", "mail.txt", "inapp.txt", "chat.txt"} {
				read(t, "internal/notify/templates/order.shipped/"+f)
			}
			if cfg := read(t, "internal/config/config.go"); strings.Count(cfg, "notify.Config") != 1 {
				t.Errorf("config:\n%s", cfg)
			}
			env, example := read(t, ".env"), read(t, ".env.example")
			if strings.Count(env, "NOTIFY_SECRET=") != 1 || len(envValue(env, "NOTIFY_SECRET")) < 32 || envValue(example, "NOTIFY_SECRET") != "" {
				t.Errorf(".env:\n%s\n.env.example:\n%s", env, example)
			}
			have := map[string]bool{}
			for _, r := range scanProjectRoutes(".") {
				have[r.method+" "+r.path] = true
			}
			if full != have["GET /notifications/stream"] || full != have["PUT /notifications/preferences"] {
				t.Errorf("nitrogen routes: notify API mounted=%v, want %v", have["GET /notifications/stream"], full)
			}
			if full {
				if roles := read(t, "internal/auth/roles.go"); strings.Count(roles, `authz.Resource("notifications", "manage")`) != 1 {
					t.Errorf("roles.go:\n%s", roles)
				}
				if id := read(t, "internal/auth/identity.go"); strings.Count(id, "identity.WithMailer(notify.AuthMailer)") != 1 ||
					strings.Count(id, "notify.Sessions.Store(id)") != 1 {
					t.Errorf("identity.go:\n%s", id)
				}
				// S2: feed streams end with their session; identity's links are sealed at rest.
				if !strings.Contains(setup, "nitronotify.StreamCheck(streamCheck)") || !strings.Contains(types, "nitronotify.Sensitive()") {
					t.Errorf("setup.go / types.go miss StreamCheck or Sensitive:\n%s\n%s", setup, types)
				}
			}
		})
	}
}
