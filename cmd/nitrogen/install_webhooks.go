package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// installWebhooks wires outgoing webhooks: WEBHOOKS_SECRET in .env, a
// Webhooks field in config, internal/webhooks with the event catalog and
// the setup, and the call in main. With a SQL engine the messages go to
// the database (webhooks/sqlstore, published in the app's transactions);
// with identity installed the management API is mounted at /webhooks behind
// its session and the webhooks.read/manage permissions.
func installWebhooks() {
	sql := mainUsesSQL()
	ident := identityInstalled()
	if err := appendEnvVars(".env", map[string]string{
		"WEBHOOKS_SECRET":      randomDevPassword() + randomDevPassword(),
		"WEBHOOKS_DEVELOPMENT": "true",
	}); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: .env: %v\n", err)
	}
	if err := appendEnvVars(".env.example", map[string]string{
		"WEBHOOKS_SECRET":      "",
		"WEBHOOKS_DEVELOPMENT": "false",
	}); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: .env.example: %v\n", err)
	}
	fmt.Println("nitrogen: updated .env, .env.example (WEBHOOKS_SECRET, WEBHOOKS_DEVELOPMENT)")

	mods := []string{"modules/webhooks"}
	if sql {
		mods = append(mods, "modules/webhooks/sqlstore")
	}
	requireNitroModules(mods...)
	patchConfigField("webhooks.Config", "\tWebhooks webhooks.Config // WEBHOOKS_*", `"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"`, "Webhooks")
	writeWebhooksStub(sql, ident)
	if ident {
		patchRolesWebhooks()
	}

	store := "memory (run `nitrogen install postgresql` first, then this again, to keep messages in the database)"
	if sql {
		store = "SQL (tables wh_*, migrated at boot; Publish inside db.InTx is an outbox)"
	}
	fmt.Println("nitrogen: webhooks ready — catalog in internal/webhooks/events.go, dispatcher started in main, store: " + store)
	if ident {
		fmt.Println("nitrogen: management API at /webhooks (webhooks.read / webhooks.manage, per tenant)")
	} else {
		fmt.Println("nitrogen: tip — run `nitrogen install identity` and then this again to mount the management API at /webhooks")
	}
	fmt.Println("nitrogen: tip — wh := webhooks.Setup(...) in main and pass wh to your use cases: wh.Publish(ctx, tenantID, \"example.created\", payload)")
	fmt.Println("nitrogen: tip — WEBHOOKS_DEVELOPMENT=true allows http:// and local receivers; keep it false in production")
}

// identityInstalled reports whether main wires the identity module.
func identityInstalled() bool {
	b, err := os.ReadFile("cmd/server/main.go")
	return err == nil && strings.Contains(string(b), "auth.SetupIdentity(")
}

// patchConfigField adds line to the Config struct unless marker is there.
func patchConfigField(marker, line, imp, name string) {
	path := configPath()
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: %s not found — add `%s` to your config\n", path, strings.TrimSpace(line))
		return
	}
	src := string(b)
	if strings.Contains(src, marker) {
		return
	}
	idx := strings.Index(src, "type Config struct {")
	end := -1
	if idx >= 0 {
		end = strings.Index(src[idx:], "\n}")
	}
	if end < 0 {
		fmt.Fprintf(os.Stderr, "nitrogen: no Config struct in %s — add `%s`\n", path, strings.TrimSpace(line))
		return
	}
	at := idx + end
	src = addImport(src[:at]+"\n"+line+src[at:], imp)
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fatalWrite(err)
	}
	fmt.Println("nitrogen: config + " + name)
}

func writeWebhooksStub(sql, ident bool) {
	mod := modulePath()
	if !(hasInternalLayout() && mod != "") {
		fmt.Println("nitrogen: tip — wire webhooks.New + Start (and Mount) in main (see examples/modules/webhooks)")
		return
	}
	dir := "internal/webhooks"
	_ = os.MkdirAll(dir, 0755)
	events := filepath.Join(dir, "events.go")
	if _, err := os.Stat(events); err != nil {
		if err := writeFile(events, webhooksEventsStub); err != nil {
			fatalWrite(err)
		}
		fmt.Printf("nitrogen: wrote %s\n", events)
	}
	path := filepath.Join(dir, "setup.go")
	if _, err := os.Stat(path); err == nil {
		fmt.Printf("nitrogen: %s exists — left as is\n", path)
	} else {
		if err := writeFile(path, webhooksSetupSource(mod, sql, ident)); err != nil {
			fatalWrite(err)
		}
		fmt.Printf("nitrogen: wrote %s\n", path)
	}
	patchMainWebhooks(mod, sql, ident)
}

func webhooksSetupSource(mod string, sql, ident bool) string {
	var imports, params, store, mount, doc []string
	imports = append(imports, `"context"`, `"log"`, "")
	if sql {
		imports = append(imports, `sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"`)
	}
	if ident {
		imports = append(imports, `"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"`)
	}
	imports = append(imports, `nitro "github.com/rodrigocelsius/go-nitro/v3"`)
	if sql {
		imports = append(imports, `"github.com/rodrigocelsius/go-nitro/modules/webhooks/sqlstore/v3"`)
	}
	imports = append(imports, `nitrowh "github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"`, "", `"`+mod+`/internal/config"`)
	params = []string{"app *nitro.App", "cfg config.Config"}
	opts := "nitrowh.WithCatalog(Events)"
	if sql {
		params = append(params, "db *sqladapter.DB")
		opts += ", nitrowh.WithStore(sqlstore.New(db))"
		store = []string{
			"\tif err := sqlstore.Migrate(context.Background(), db); err != nil {",
			"\t\tlog.Fatalf(\"webhooks: migrate: %v\", err)",
			"\t}",
		}
		doc = append(doc, "// Messages and deliveries live in the wh_* tables (created here, idempotent):",
			"// wh.Publish inside db.InTx is committed or rolled back with the business",
			"// change (outbox).")
	} else {
		doc = append(doc, "// Messages live in memory: run `nitrogen install postgresql` (or sqlite) and",
			"// wire webhooks/sqlstore to keep them across restarts.")
	}
	if ident {
		params = append(params, "auth nitro.Handler")
		mount = []string{
			"\t// Per-tenant management API (endpoints, secrets, messages, resend),",
			"\t// behind the session: the tenant and webhooks.read / webhooks.manage",
			"\t// come from identity's authz.",
			"\twh.Mount(app, \"/webhooks\", nitrowh.Use(auth),",
			"\t\tnitrowh.TenantOf(func(c *nitro.Ctx) (string, error) {",
			"\t\t\ts, err := authz.From(c)",
			"\t\t\tif err != nil {",
			"\t\t\t\treturn \"\", err",
			"\t\t\t}",
			"\t\t\treturn s.TenantID, nil",
			"\t\t}),",
			"\t\tnitrowh.AuthorizeWith(func(c *nitro.Ctx, perm string) error { return authz.Authorize(c, perm, nil) }),",
			"\t)",
		}
	} else {
		mount = []string{
			"\t// Management API: run `nitrogen install identity`, then this again; or",
			"\t// wh.Mount(app, \"/webhooks\", nitrowh.TenantOf(…), nitrowh.AuthorizeWith(…))",
			"\t// with your own authentication.",
			"\t_ = app",
		}
	}
	var b strings.Builder
	b.WriteString("package webhooks\n\nimport (\n")
	for _, imp := range imports {
		if imp == "" {
			b.WriteString("\n")
			continue
		}
		b.WriteString("\t" + imp + "\n")
	}
	b.WriteString(")\n\n")
	b.WriteString("// Setup builds the webhooks and starts the dispatcher (retries with backoff,\n")
	b.WriteString("// signed with Standard Webhooks). Call wh.Publish from the use cases.\n")
	for _, d := range doc {
		b.WriteString(d + "\n")
	}
	b.WriteString("func Setup(" + strings.Join(params, ", ") + ") *nitrowh.Webhooks {\n")
	for _, l := range store {
		b.WriteString(l + "\n")
	}
	b.WriteString("\twh, err := nitrowh.New(cfg.Webhooks, " + opts + ")\n")
	b.WriteString("\tif err != nil {\n\t\tlog.Fatalf(\"webhooks: %v\", err)\n\t}\n")
	for _, l := range mount {
		b.WriteString(l + "\n")
	}
	b.WriteString("\tgo func() {\n\t\tif err := wh.Start(context.Background()); err != nil {\n\t\t\tlog.Printf(\"webhooks: dispatcher: %v\", err)\n\t\t}\n\t}()\n")
	b.WriteString("\treturn wh\n}\n")
	return b.String()
}

func patchMainWebhooks(mod string, sql, ident bool) {
	path := "cmd/server/main.go"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(b)
	if strings.Contains(src, "webhooks.Setup(") {
		return
	}
	if !strings.Contains(src, "handler.Register(") {
		fmt.Println("nitrogen: tip — call webhooks.Setup(app, cfg, …) in main")
		return
	}
	if h := fmt.Sprintf("\t%q\n", mod+"/internal/handler"); strings.Contains(src, h) {
		src = strings.Replace(src, h, h+fmt.Sprintf("\t%q\n", mod+"/internal/webhooks"), 1)
	} else {
		src = addImport(src, fmt.Sprintf("%q", mod+"/internal/webhooks"))
	}
	args := []string{"app", "cfg"}
	if sql {
		args = append(args, "db")
	}
	if ident {
		// The identity's middleware guards the management API.
		re := regexp.MustCompile(`(?m)^(\t)(?:_ = )?auth\.SetupIdentity\(`)
		if !regexp.MustCompile(`(?m)^\t\w+ :?= auth\.SetupIdentity\(`).MatchString(src) || strings.Contains(src, "_ = auth.SetupIdentity(") {
			src = re.ReplaceAllString(src, "${1}id := auth.SetupIdentity(")
		}
		v := regexp.MustCompile(`(?m)^\t(\w+) :?= auth\.SetupIdentity\(`).FindStringSubmatch(src)
		name := "id"
		if v != nil {
			name = v[1]
		}
		args = append(args, name+".Middleware()")
	}
	call := "\twebhooks.Setup(" + strings.Join(args, ", ") + ") // wh := … and pass it to your use cases for wh.Publish\n"
	src = strings.Replace(src, "\thandler.Register(", call+"\thandler.Register(", 1)
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: main: %v\n", err)
		return
	}
	fmt.Println("nitrogen: wired webhooks.Setup in cmd/server/main.go")
}

// patchRolesWebhooks declares webhooks.read and webhooks.manage in the
// identity's permission catalog (Mount checks them; admin's "*" covers them).
func patchRolesWebhooks() {
	path := "internal/auth/roles.go"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(b)
	if strings.Contains(src, `"webhooks"`) || !strings.Contains(src, "authz.Define(\n") {
		return
	}
	src = strings.Replace(src, "authz.Define(\n", "authz.Define(\n\tauthz.Resource(\"webhooks\", \"read\", \"manage\"),\n", 1)
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: roles: %v\n", err)
		return
	}
	fmt.Println("nitrogen: internal/auth/roles.go + webhooks.read, webhooks.manage")
}

const webhooksEventsStub = `package webhooks

import nitrowh "github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"

// Events is the catalog of event types the app publishes (dotted lower
// case). Publish refuses a type not declared here; the example payload is
// shown by GET /webhooks/event-types.
var Events = nitrowh.Define(
	nitrowh.Event("example.created", "An example was created", map[string]any{"id": "ex_1"}),
	// With identity, account events can be forwarded from its hooks:
	// identity.WithHooks(identity.Hooks{OnEvent: func(ctx context.Context, e identity.Event) {
	//     if e.Type == identity.EventRegistered { _, _ = wh.Publish(ctx, e.TenantID, "account.created", …) }
	// }})
	// after declaring nitrowh.Event("account.created", "An account was created", nil) here.
)
`
