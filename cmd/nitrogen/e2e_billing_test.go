package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestBillingRouteTable keeps the route tables of `nitrogen routes` in step
// with billing's Mount and MountAdmin.
func TestBillingRouteTable(t *testing.T) {
	re := regexp.MustCompile(`(?m)^\s*(?:g|app\.Group\(prefix\))\.(Get|Post|Put|Patch|Delete)\("([^"]+)"`)
	for file, want := range map[string][][2]string{"routes.go": billingRoutes, "admin.go": billingAdminRoutes} {
		b, err := os.ReadFile(filepath.Join("..", "..", "modules", "billing", file))
		if err != nil {
			t.Skipf("billing sources not found: %v", err)
		}
		var got [][2]string
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			got = append(got, [2]string{strings.ToUpper(m[1]), m[2]})
		}
		if file == "routes.go" {
			got = slices.Insert(got, 1, billingWebhookRoutes[0]) // b.MountWebhooks(app, prefix)
		}
		if !slices.Equal(got, want) {
			t.Errorf("billing/%s routes changed:\n got  %v\n want %v", file, got, want)
		}
	}
}

// TestE2E_InstallBilling runs new → [install postgresql → identity → notify →
// webhooks] → install billing (twice), and requires the generated app to
// tidy, build, vet and test.
func TestE2E_InstallBilling(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e: runs go build on a generated app")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	nitroRoot := filepath.Clean(filepath.Join(cwd, "../.."))
	if _, err := os.Stat(filepath.Join(nitroRoot, "billing", "go.mod")); err != nil {
		t.Skip("cannot locate the go-nitro checkout for --nitro-path")
	}
	for _, c := range []struct {
		name, provider string
		full           bool
	}{{"memory", "manual", false}, {"postgresql+identity+notify+webhooks", "asaas", true}, {"stripe", "stripe", false}, {"mercadopago", "mercadopago", false}} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			t.Cleanup(func() { _ = os.Chdir(cwd) })
			if err := os.Chdir(root); err != nil {
				t.Fatal(err)
			}
			cmdNew([]string{"shop", "--module", "example.com/shop", "--nitro-path", nitroRoot})
			if err := os.Chdir(filepath.Join(root, "shop")); err != nil {
				t.Fatal(err)
			}
			if c.full {
				cmdInstall([]string{"postgresql"})
				cmdInstall([]string{"identity"})
				cmdInstall([]string{"notify"})
				cmdInstall([]string{"webhooks"})
			}
			cmdInstall([]string{"billing", "--provider", c.provider})
			cmdInstall([]string{"billing", "--provider=" + c.provider}) // idempotent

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
					stub, _ := os.ReadFile("internal/billing/setup.go")
					t.Fatalf("go %v: %v\n%s\n--- main.go\n%s\n--- setup.go\n%s", args, err, out, main, stub)
				}
			}
			main := read(t, "cmd/server/main.go")
			call := "billing.Setup(app, cfg)"
			if c.full {
				call = "billing.Setup(app, cfg, db, id, ntf, wh)"
			}
			if strings.Count(main, "billing.Setup(") != 1 || !strings.Contains(main, call) {
				t.Errorf("main.go wiring (want one %s):\n%s", call, main)
			}
			setup := read(t, "internal/billing/setup.go")
			if !strings.Contains(setup, c.provider+".Provider{") || c.full != strings.Contains(setup, "sqlstore.Migrate") ||
				c.full != strings.Contains(setup, `b.MountAdmin(app, "/admin/billing"`) {
				t.Errorf("setup.go:\n%s", setup)
			}
			if cfg := read(t, "internal/config/config.go"); strings.Count(cfg, "billing.Config") != 1 {
				t.Errorf("config:\n%s", cfg)
			}
			if env := read(t, ".env"); strings.Count(env, "BILLING_CURRENCY=") != 1 {
				t.Errorf(".env:\n%s", env)
			}
			have := map[string]bool{}
			for _, r := range scanProjectRoutes(".") {
				have[r.method+" "+r.path] = true
			}
			if !have["POST /billing/webhooks/:provider"] || c.full != have["GET /billing/plans"] || c.full != have["POST /admin/billing/invoices/:id/refund"] {
				t.Errorf("nitrogen routes: %v", have)
			}
			if c.full {
				if roles := read(t, "internal/auth/roles.go"); strings.Count(roles, `authz.Resource("billing", "read", "manage", "admin")`) != 1 {
					t.Errorf("roles.go:\n%s", roles)
				}
				if types := read(t, "internal/notify/types.go"); strings.Count(types, `"billing.payment_failed"`) != 1 {
					t.Errorf("notify types:\n%s", types)
				}
				if ev := read(t, "internal/webhooks/events.go"); strings.Count(ev, `"invoice.paid"`) != 1 {
					t.Errorf("webhooks events:\n%s", ev)
				}
			}
		})
	}
}
