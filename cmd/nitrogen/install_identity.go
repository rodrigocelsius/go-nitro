package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// installIdentity wires the identity module (accounts, sessions, MFA, roles):
// IDENTITY_* in the env files, an Identity field in config, internal/auth
// with the setup and a sample role catalog, and the call in main. With a SQL
// engine installed (run `nitrogen install <db>` first) accounts go to the
// database through identity/sqlstore, migrated at boot; otherwise memory.
func installIdentity() {
	sql := mainUsesSQL()
	if err := appendEnvVars(".env", map[string]string{
		"IDENTITY_SECRET":  randomDevPassword() + randomDevPassword(),
		"IDENTITY_APP_URL": "http://localhost:8080",
		"SMTP_URL":         "",
	}); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: .env: %v\n", err)
	}
	if err := appendEnvVars(".env.example", map[string]string{
		"IDENTITY_SECRET":  "",
		"IDENTITY_APP_URL": "https://app.example.com",
		"SMTP_URL":         "",
	}); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: .env.example: %v\n", err)
	}
	fmt.Println("nitrogen: updated .env, .env.example (IDENTITY_SECRET, IDENTITY_APP_URL, SMTP_URL)")

	mods := []string{"modules/identity"}
	if sql {
		mods = append(mods, "modules/identity/sqlstore")
	}
	requireNitroModules(mods...)
	patchConfigIdentity()
	writeIdentityStub(sql)

	store := "memory (run `nitrogen install postgresql` first, then this again, to keep accounts in the database)"
	if sql {
		store = "SQL (tables auth_*, migrated at boot)"
	}
	fmt.Println("nitrogen: identity ready — /auth (register, login, MFA, sessions), /admin/accounts, store: " + store)
	fmt.Println("nitrogen: tip — every Resource now requires a session (ResourceConfig.Public opts out); roles in internal/auth/roles.go")
	fmt.Println("nitrogen: tip — set SMTP_URL for real e-mails (without it they go to the log); keep IDENTITY_SECRET secret and stable")
}

// mainUsesSQL reports whether cmd/server/main.go opens the SQL database.
func mainUsesSQL() bool {
	b, err := os.ReadFile("cmd/server/main.go")
	return err == nil && strings.Contains(string(b), "sqladapter.OpenEnv")
}

// requireNitroModules adds go-nitro modules to go.mod: local replaces and a
// require when the project builds against a checkout (--nitro-path), go get
// otherwise.
func requireNitroModules(mods ...string) {
	if nitroRootFromGoMod() == "" {
		pkgs := make([]string, len(mods))
		for i, m := range mods {
			pkgs[i] = nitroModulePath(m)
		}
		goGetPackages(pkgs...)
		return
	}
	if err := ensureLocalNitroReplaces(mods...); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: go.mod replace: %v\n", err)
		return
	}
	b, err := os.ReadFile("go.mod")
	if err != nil {
		return
	}
	src := string(b)
	var add strings.Builder
	for _, m := range mods {
		path := nitroModulePath(m)
		if !regexp.MustCompile(`(?m)^\s*(require\s+)?` + regexp.QuoteMeta(path) + `\s+v`).MatchString(src) {
			fmt.Fprintf(&add, "\nrequire %s %s\n", path, frameworkVersion)
		}
	}
	if add.Len() > 0 {
		_ = writeFileFmt("go.mod", []byte(strings.TrimRight(src, "\n")+"\n"+add.String()), 0644)
	}
	fmt.Println("nitrogen: go.mod + " + strings.Join(mods, ", ") + " (run go mod tidy)")
}

func patchConfigIdentity() {
	path := configPath()
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: %s not found — add `Identity identity.Config` to your config\n", path)
		return
	}
	src := string(b)
	if strings.Contains(src, "identity.Config") {
		return
	}
	idx := strings.Index(src, "type Config struct {")
	if idx < 0 {
		fmt.Fprintf(os.Stderr, "nitrogen: no Config struct in %s — add `Identity identity.Config`\n", path)
		return
	}
	end := strings.Index(src[idx:], "\n}")
	if end < 0 {
		return
	}
	at := idx + end
	src = src[:at] + "\n\tIdentity identity.Config // IDENTITY_*, SMTP_URL" + src[at:]
	src = addImport(src, `"github.com/rodrigocelsius/go-nitro/modules/identity/v3"`)
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fatalWrite(err)
	}
	fmt.Println("nitrogen: config + Identity")
}

// addImport adds imp to the file's imports (single or grouped form).
func addImport(src, imp string) string {
	if strings.Contains(src, imp) {
		return src
	}
	if i := strings.Index(src, "import ("); i >= 0 {
		return src[:i+len("import (")] + "\n\t" + imp + src[i+len("import ("):]
	}
	if m := regexp.MustCompile(`(?m)^import (.+)$`).FindStringSubmatchIndex(src); m != nil {
		return src[:m[0]] + "import (\n\t" + src[m[2]:m[3]] + "\n\t" + imp + "\n)" + src[m[1]:]
	}
	return src
}

func writeIdentityStub(sql bool) {
	mod := modulePath()
	if !(hasInternalLayout() && mod != "") {
		fmt.Println("nitrogen: tip — wire identity.New + Mount in main (see examples/modules/identity)")
		return
	}
	dir := "internal/auth"
	_ = os.MkdirAll(dir, 0755)

	rolesPath := filepath.Join(dir, "roles.go")
	if _, err := os.Stat(rolesPath); err != nil {
		if err := writeFile(rolesPath, identityRolesStub); err != nil {
			fatalWrite(err)
		}
		fmt.Printf("nitrogen: wrote %s\n", rolesPath)
	}

	path := filepath.Join(dir, "identity.go")
	if _, err := os.Stat(path); err == nil {
		fmt.Printf("nitrogen: %s exists — left as is\n", path)
	} else {
		body := identityMemoryStub
		if sql {
			body = identitySQLStub
		}
		body = strings.ReplaceAll(body, "{{MOD}}", mod)
		if err := writeFile(path, body); err != nil {
			fatalWrite(err)
		}
		fmt.Printf("nitrogen: wrote %s\n", path)
	}
	patchMainIdentity(mod, sql)
}

func patchMainIdentity(mod string, sql bool) {
	path := "cmd/server/main.go"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(b)
	if strings.Contains(src, "auth.SetupIdentity(") {
		return
	}
	if !strings.Contains(src, "handler.Register(") {
		fmt.Println("nitrogen: tip — call auth.SetupIdentity(app, cfg) in main before your routes")
		return
	}
	if h := fmt.Sprintf("\t%q\n", mod+"/internal/handler"); strings.Contains(src, h) {
		src = strings.Replace(src, h, fmt.Sprintf("\t%q\n", mod+"/internal/auth")+h, 1)
	} else {
		src = addImport(src, fmt.Sprintf("%q", mod+"/internal/auth"))
	}
	call := "\tauth.SetupIdentity(app, cfg)\n"
	if sql {
		call = "\tauth.SetupIdentity(app, cfg, db)\n"
	}
	src = strings.Replace(src, "\thandler.Register(", call+"\thandler.Register(", 1)
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: main: %v\n", err)
		return
	}
	fmt.Println("nitrogen: wired auth.SetupIdentity in cmd/server/main.go")
}

const identityRolesStub = `package auth

import "github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"

// Perms is the permission catalog: resource.action. Declare each Resource
// command as an action too (authz.ResourceGuard checks it).
var Perms = authz.Define(
	authz.Resource("users", "manage"),
	authz.Resource("reports", "read"),
)

// Roles grant permissions ("resource.*" or "*" for all). Assign them with
// POST /admin/accounts/:id/roles or id.AssignRole; an unknown permission
// fails the boot.
var Roles = authz.Roles{
	"admin":  {"*"},
	"member": {"reports.read"},
}
`

const identityMemoryStub = `package auth

import (
	"log"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	nitro "github.com/rodrigocelsius/go-nitro/v3"

	"{{MOD}}/internal/config"
)

// SetupIdentity mounts /auth (accounts, sessions, MFA) and /admin/accounts,
// and makes every Resource require a session. Accounts live in memory: run
// ` + "`nitrogen install postgresql`" + ` (or sqlite) and wire identity/sqlstore to keep them.
func SetupIdentity(app *nitro.App, cfg config.Config) *identity.Identity {
	// NITRO_ENV=development relaxes the cookie for http://localhost.
	id, err := identity.New(cfg.Identity, identity.WithAuthorizer(authz.MustNew(Perms, Roles)))
	if err != nil {
		log.Fatalf("identity: %v", err)
	}
	id.Mount(app, "/auth")
	id.MountAdmin(app, "/admin", "users.manage")
	app.SetDefaultResourceMiddleware(id.Middleware())
	return id
}
`

const identitySQLStub = `package auth

import (
	"context"
	"log"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/sqlstore/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	nitro "github.com/rodrigocelsius/go-nitro/v3"

	"{{MOD}}/internal/config"
)

// SetupIdentity creates the auth_* tables (idempotent), mounts /auth
// (accounts, sessions, MFA) and /admin/accounts, and makes every Resource
// require a session.
func SetupIdentity(app *nitro.App, cfg config.Config, db *sqladapter.DB) *identity.Identity {
	if err := sqlstore.Migrate(context.Background(), db); err != nil {
		log.Fatalf("identity: migrate: %v", err)
	}
	// NITRO_ENV=development relaxes the cookie for http://localhost.
	id, err := identity.New(cfg.Identity,
		identity.WithStore(sqlstore.New(db)),
		identity.WithAuthorizer(authz.MustNew(Perms, Roles)),
	)
	if err != nil {
		log.Fatalf("identity: %v", err)
	}
	id.Mount(app, "/auth")
	id.MountAdmin(app, "/admin", "users.manage")
	app.SetDefaultResourceMiddleware(id.Middleware())
	return id
}
`
