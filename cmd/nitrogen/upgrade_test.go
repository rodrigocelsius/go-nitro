package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV3Import(t *testing.T) {
	for in, want := range map[string]string{
		"/v2":                             "/v3",
		"/pkg/v2":                         "/v3",
		"/pkg/uuid/v2":                    "/core/v3/uuid",
		"/domain/v2/money":                "/core/v3/domain/money",
		"/usecases/v2/validator/br":       "/core/v3/usecases/validator/br",
		"/queue/v2":                       "/core/v3/queue",
		"/identity/v2/authz":              "/modules/identity/v3/authz",
		"/identity/sqlstore/v2":           "/modules/identity/sqlstore/v3",
		"/storage/s3/v2":                  "/modules/storage/s3/v3",
		"/data/adapter/sql/v2":            "/data/adapter/sql/v3",
		"/adapters/auth/jwt/v2":           "/adapters/auth/jwt/v3",
		"/adapters/otel/v2/otlp":          "/adapters/otel/v3/otlp",
		"/blinq/provider/mongo/driver/v2": "/blinq/provider/mongo/driver/v3",
	} {
		if got, ok := v3Import(nitroBase + in); !ok || got != nitroBase+want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
	for _, same := range []string{nitroBase + "/v3", nitroBase + "/core/v3/uuid", "github.com/acme/go-nitro/pkg/v2", "fmt"} {
		if got, ok := v3Import(same); ok || got != same {
			t.Errorf("%s must stay, got %s", same, got)
		}
	}
}

func TestUpgradeTree(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(dir, name)); return string(b) }
	write("go.mod", `module example.com/app

go 1.26.0

toolchain go1.26.3

require (
	github.com/rodrigocelsius/go-nitro/pkg/v2 v2.4.6
	github.com/rodrigocelsius/go-nitro/usecases/v2 v2.4.6 // indirect
	github.com/rodrigocelsius/go-nitro/domain/v2 v2.4.6
	github.com/rodrigocelsius/go-nitro/data/repository/v2 v2.4.6 // indirect
	golang.org/x/text v0.44.0
)

require github.com/rodrigocelsius/go-nitro/identity/v2 v2.4.6

replace (
	github.com/rodrigocelsius/go-nitro/pkg/v2 => ../go-nitro/pkg
	github.com/rodrigocelsius/go-nitro/domain/v2 => ../go-nitro/domain
	github.com/rodrigocelsius/go-nitro/usecases/v2 => ../go-nitro/usecases
	github.com/rodrigocelsius/go-nitro/data/repository/v2 => ../go-nitro/data/repository
)

replace github.com/rodrigocelsius/go-nitro/identity/v2 => ../go-nitro/identity
`)
	write("main.go", `package main

import (
	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
	"github.com/rodrigocelsius/go-nitro/pkg/uuid/v2"
)

type row struct{ IP func() string }

func h(c *nitro.Ctx) error {
	r := row{}
	_ = r.IP() // not a Ctx
	_ = nitro.Contains([]string{}, c.IP())
	_ = uuid.New()
	func() { c := r; _ = c.IP() }() // shadowed
	return c.OK(c.QueryIntDefault("page", 1))
}
`)
	write("Dockerfile", "FROM golang:1.25-alpine AS build\n")
	write("go.work", "go 1.26.0\n")
	write("vendor/x/x.go", "package x\n\nimport _ \"github.com/rodrigocelsius/go-nitro/pkg/v2\"\n")

	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(outside, []byte("package x\n\nimport _ \"github.com/rodrigocelsius/go-nitro/pkg/v2\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(outside, filepath.Join(dir, "link.go"))

	if changed, _, err := upgradeTree(dir, true); err != nil || len(changed) != 2 || strings.Contains(read("main.go"), "/v3") {
		t.Fatalf("dry run: %v %v", changed, err)
	}
	_, notes, err := upgradeTree(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	mod := read("go.mod")
	for _, name := range []string{"Dockerfile", "go.work"} {
		if !strings.Contains(strings.Join(notes, "\n"), filepath.Join(dir, name)+": names Go 1.2") {
			t.Errorf("no note about the Go version of %s: %v", name, notes)
		}
	}
	if strings.Contains(mod, "toolchain") {
		t.Errorf("old toolchain line kept:\n%s", mod)
	}
	for _, want := range []string{
		"\ngo " + minGo + "\n",
		"\tgithub.com/rodrigocelsius/go-nitro/v3 " + frameworkVersion + "\n",
		"\tgithub.com/rodrigocelsius/go-nitro/core/v3 " + frameworkVersion + "\n",
		"require github.com/rodrigocelsius/go-nitro/modules/identity/v3 " + frameworkVersion + "\n",
		"\tgithub.com/rodrigocelsius/go-nitro/v3 => ../go-nitro\n",
		"\tgithub.com/rodrigocelsius/go-nitro/core/v3 => ../go-nitro/core\n",
		"replace github.com/rodrigocelsius/go-nitro/modules/identity/v3 => ../go-nitro/modules/identity\n",
		"golang.org/x/text v0.44.0",
	} {
		if !strings.Contains(mod, want) {
			t.Errorf("go.mod misses %q:\n%s", want, mod)
		}
	}
	if strings.Contains(mod, "/v2") || strings.Count(mod, "core/v3") != 2 {
		t.Errorf("leftover or repeated lines:\n%s", mod)
	}
	src := read("main.go")
	for _, want := range []string{`nitro "github.com/rodrigocelsius/go-nitro/v3"`, `"github.com/rodrigocelsius/go-nitro/core/v3/uuid"`, `c.ClientIP())`, `c.Int("page", 1)`, "r.IP()", "c := r; _ = c.IP()"} {
		if !strings.Contains(src, want) {
			t.Errorf("main.go misses %q:\n%s", want, src)
		}
	}
	if len(notes) != 3 || !strings.Contains(notes[2], "slices.Contains") {
		t.Errorf("notes: %v", notes)
	}
	if strings.Contains(read("vendor/x/x.go"), "/v3") {
		t.Error("vendor must not be touched")
	}
	if b, _ := os.ReadFile(outside); strings.Contains(string(b), "/v3") {
		t.Error("a file outside the application was changed through a symlink")
	}
	if changed, _, _ := upgradeTree(dir, false); len(changed) != 0 {
		t.Errorf("second run changed %v", changed)
	}
}
