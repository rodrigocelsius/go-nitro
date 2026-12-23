package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// installNotify wires notifications: NOTIFY_SECRET in .env, a Notify field
// in config, internal/notify with the type catalog, templates and setup,
// and the call in main. With a SQL engine notifications live in the
// database (notify/sqlstore; Send inside db.InTx is an outbox); with
// identity installed the feed API is mounted at /notifications behind its
// session, and identity's e-mails (verification, password reset…) go
// through notify.
func installNotify() {
	sql := mainUsesSQL()
	ident := identityInstalled()
	if err := appendEnvVars(".env", map[string]string{
		"NOTIFY_SECRET":      randomDevPassword() + randomDevPassword(),
		"NOTIFY_DEVELOPMENT": "true",
		"NOTIFY_APP_URL":     "http://localhost:8080",
	}); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: .env: %v\n", err)
	}
	if err := appendEnvVars(".env.example", map[string]string{
		"NOTIFY_SECRET":      "",
		"NOTIFY_DEVELOPMENT": "false",
		"NOTIFY_APP_URL":     "",
		"SMTP_URL":           "",
		"SMTP_FROM":          "",
	}); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: .env.example: %v\n", err)
	}
	fmt.Println("nitrogen: updated .env, .env.example (NOTIFY_SECRET, NOTIFY_DEVELOPMENT, NOTIFY_APP_URL)")

	// notify uses webhooks/safehttp for chat targets and Web Push.
	mods := []string{"modules/notify", "modules/webhooks"}
	if sql {
		mods = append(mods, "modules/notify/sqlstore")
	}
	requireNitroModules(mods...)
	patchConfigField("notify.Config", "\tNotify notify.Config // NOTIFY_*, SMTP_URL", `"github.com/rodrigocelsius/go-nitro/modules/notify/v3"`, "Notify")
	writeNotifyStub(sql, ident)
	if ident {
		patchRolesNotify()
	}

	store := "memory (run `nitrogen install postgresql` first, then this again, to keep notifications in the database)"
	if sql {
		store = "SQL (tables ntf_*, migrated at boot; Send inside db.InTx is an outbox)"
	}
	fmt.Println("nitrogen: notify ready — types in internal/notify/types.go, templates in internal/notify/templates, store: " + store)
	if ident {
		fmt.Println("nitrogen: feed, preferences and stream at /notifications; identity's e-mails now go through notify")
	} else {
		fmt.Println("nitrogen: tip — run `nitrogen install identity` and then this again to mount the feed API at /notifications")
	}
	fmt.Println("nitrogen: tip — nitrogen make:notification order.shipped --mail --inapp adds a type; n.Send(ctx, \"order.shipped\", nitronotify.To(userID), data)")
	fmt.Println("nitrogen: tip — without SMTP_URL e-mails go to the log; NOTIFY_DEVELOPMENT=true allows http:// chat targets: keep it false in production")
}

func writeNotifyStub(sql, ident bool) {
	mod := modulePath()
	if !(hasInternalLayout() && mod != "") {
		fmt.Println("nitrogen: tip — wire notify.New + Start (and Mount) in main (see examples/modules/notify)")
		return
	}
	dir := "internal/notify"
	_ = os.MkdirAll(filepath.Join(dir, "templates"), 0755)
	types := filepath.Join(dir, "types.go")
	if _, err := os.Stat(types); err != nil {
		if err := writeFile(types, notifyTypesSource(ident)); err != nil {
			fatalWrite(err)
		}
		fmt.Printf("nitrogen: wrote %s\n", types)
		files := map[string]string{
			"example.created/mail.subject.txt":    "Example {{.Data.name}} created\n",
			"example.created/mail.txt":            "Hi {{.Recipient.Name}},\n\nthe example {{.Data.name}} was created.\n",
			"example.created/inapp.txt":           "Example {{.Data.name}} created\nIt is ready to use.\n",
			"example.created/pt/mail.subject.txt": "Exemplo {{.Data.name}} criado\n",
		}
		if ident {
			files["auth.message/mail.subject.txt"] = "{{.Data.Subject}}\n"
			files["auth.message/mail.txt"] = "{{.Data.Text}}\n"
		}
		for name, body := range files {
			p := filepath.Join(dir, "templates", filepath.FromSlash(name))
			_ = os.MkdirAll(filepath.Dir(p), 0755)
			if err := writeFile(p, body); err != nil {
				fatalWrite(err)
			}
		}
		fmt.Printf("nitrogen: wrote %s/templates\n", dir)
	}
	if ident {
		auth := filepath.Join(dir, "identity.go")
		if _, err := os.Stat(auth); err != nil {
			if err := writeFile(auth, notifyIdentityStub); err != nil {
				fatalWrite(err)
			}
			fmt.Printf("nitrogen: wrote %s\n", auth)
		}
	}
	path := filepath.Join(dir, "setup.go")
	if _, err := os.Stat(path); err == nil {
		fmt.Printf("nitrogen: %s exists — left as is\n", path)
	} else {
		if err := writeFile(path, notifySetupSource(mod, sql, ident)); err != nil {
			fatalWrite(err)
		}
		fmt.Printf("nitrogen: wrote %s\n", path)
	}
	if ident {
		patchIdentityMailer(mod)
	}
	patchMainNotify(mod, sql, ident)
}

const notifyTypesMarker = "\t// nitrogen:types — make:notification adds types above this line\n"

func notifyTypesSource(ident bool) string {
	var b strings.Builder
	b.WriteString(`package notify

import (
	"embed"

	nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"
)

// templates holds one directory per type, a file per channel part
// (mail.subject.txt, mail.txt, mail.html, inapp.txt, sms.txt, push.txt…)
// and subdirectories per locale (pt/, pt-BR/) overriding any of them.
//
//go:embed templates
var templates embed.FS

// Types is the catalog of notifications the app sends. Templates are
// checked against each Sample at boot. Send refuses a type not declared.
var Types = nitronotify.Define(templates,
	nitronotify.Type("example.created", nitronotify.Channels(nitronotify.Mail, nitronotify.InApp),
		nitronotify.Sample(map[string]any{"id": "ex_1", "name": "First"})),
`)
	if ident {
		b.WriteString(`	// identity's e-mails (verification, password reset, security notices):
	// required, so preferences and unsubscribe links never stop them;
	// sensitive, so their links are sealed at rest.
	nitronotify.Type("auth.message", nitronotify.Category("account"), nitronotify.Channels(nitronotify.Mail),
		nitronotify.Required(), nitronotify.Sensitive(),
		nitronotify.Sample(AuthMessage{Kind: "verify_email", Subject: "Verify", Text: "Open the link"})),
`)
	}
	b.WriteString(notifyTypesMarker + ")\n")
	return b.String()
}

const notifyIdentityStub = `package notify

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// AuthMessage is the data of auth.message: identity renders the text.
type AuthMessage struct {
	Kind    string
	Subject string
	Text    string
}

// AuthMailer is identity's Mailer (identity.WithMailer): its e-mails become
// auth.message notifications, retried and listed with the other deliveries.
var AuthMailer = &authMailer{}

type authMailer struct{ n atomic.Pointer[nitronotify.Notify] }

func (m *authMailer) Send(ctx context.Context, msg identity.Message) error {
	n := m.n.Load()
	if n == nil {
		return errors.New("notify: not set up")
	}
	_, err := n.Send(ctx, "auth.message", []nitronotify.Recipient{{Email: msg.To}},
		AuthMessage{Kind: msg.Kind, Subject: msg.Subject, Text: msg.Text})
	return err
}

// Sessions is identity (auth.SetupIdentity stores it): a feed stream ends
// at its next heartbeat once its session does (logout, revocation,
// password change, account disabled).
var Sessions atomic.Pointer[identity.Identity]

func streamCheck(c *nitro.Ctx) func(context.Context) error {
	if id := Sessions.Load(); id != nil {
		return id.SessionCheck(c)
	}
	return nil
}
`

func notifySetupSource(mod string, sql, ident bool) string {
	imports := []string{`"context"`, `"log"`, `"os"`, `"os/signal"`, `"syscall"`, ""}
	if sql {
		imports = append(imports, `sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"`)
	}
	if ident {
		imports = append(imports, `"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"`)
	}
	if sql {
		imports = append(imports, `"github.com/rodrigocelsius/go-nitro/modules/notify/sqlstore/v3"`)
	}
	imports = append(imports, `nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"`, `nitro "github.com/rodrigocelsius/go-nitro/v3"`,
		"", `"`+mod+`/internal/config"`)
	params := []string{"app *nitro.App", "cfg config.Config"}
	opts := "nitronotify.WithTypes(Types), nitronotify.WithMail(sender)"
	var b strings.Builder
	b.WriteString("package notify\n\nimport (\n")
	for _, imp := range imports {
		if imp == "" {
			b.WriteString("\n")
			continue
		}
		b.WriteString("\t" + imp + "\n")
	}
	b.WriteString(")\n\n")
	b.WriteString("// Setup builds notify, mounts its API and starts the dispatcher (retries,\n")
	b.WriteString("// digests, preferences). Call n.Send from the use cases.\n")
	if sql {
		params = append(params, "db *sqladapter.DB")
		opts += ", nitronotify.WithStore(sqlstore.New(db))"
		b.WriteString("// Notifications live in the ntf_* tables (created here, idempotent): Send\n")
		b.WriteString("// inside db.InTx is committed or rolled back with the business change.\n")
	} else {
		b.WriteString("// Notifications live in memory: run `nitrogen install postgresql` (or\n")
		b.WriteString("// sqlite) and wire notify/sqlstore to keep them across restarts.\n")
	}
	if ident {
		params = append(params, "auth nitro.Handler")
	}
	b.WriteString("func Setup(" + strings.Join(params, ", ") + ") *nitronotify.Notify {\n")
	if sql {
		b.WriteString("\tif err := sqlstore.Migrate(context.Background(), db); err != nil {\n\t\tlog.Fatalf(\"notify: migrate: %v\", err)\n\t}\n")
	}
	b.WriteString("\t// SMTP_URL / SMTP_FROM; without them e-mails are written to the log.\n")
	b.WriteString("\tsender, err := cfg.Notify.MailSender()\n\tif err != nil {\n\t\tlog.Fatalf(\"notify: %v\", err)\n\t}\n")
	b.WriteString("\tn, err := nitronotify.New(cfg.Notify, " + opts + ")\n")
	b.WriteString("\tif err != nil {\n\t\tlog.Fatalf(\"notify: %v\", err)\n\t}\n")
	if ident {
		b.WriteString(`	// The signed-in user's feed, preferences, stream (SSE) and devices; the
	// tenant's chat targets and delivery log need notifications.manage.
	n.Mount(app, "/notifications", nitronotify.Use(auth),
		nitronotify.RecipientOf(func(c *nitro.Ctx) (string, string, error) {
			s, err := authz.From(c)
			if err != nil {
				return "", "", err
			}
			return s.TenantID, s.ID, nil
		}),
		nitronotify.TenantOf(func(c *nitro.Ctx) (string, error) {
			s, err := authz.From(c)
			if err != nil {
				return "", err
			}
			return s.TenantID, nil
		}),
		nitronotify.AuthorizeWith(func(c *nitro.Ctx, perm string) error { return authz.Authorize(c, perm, nil) }),
		nitronotify.StreamCheck(streamCheck),
	)
	AuthMailer.n.Store(n)
`)
	} else {
		b.WriteString("\t// Feed API: run `nitrogen install identity`, then this again; or\n")
		b.WriteString("\t// n.Mount(app, \"/notifications\", nitronotify.RecipientOf(…)) with your own authentication.\n")
		b.WriteString("\t_ = app\n")
	}
	b.WriteString(`	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		defer stop()
		if err := n.Start(ctx); err != nil {
			log.Printf("notify: dispatcher: %v", err)
		}
	}()
	// Open feed streams end at the signal, so shutdown does not wait for them.
	go func() {
		<-ctx.Done()
		n.CloseStreams()
	}()
	return n
}
`)
	return b.String()
}

// patchIdentityMailer hands identity's e-mails to notify (AuthMailer).
func patchIdentityMailer(mod string) {
	path := "internal/auth/identity.go"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(b)
	const opt = "identity.WithAuthorizer(authz.MustNew(Perms, Roles))"
	if strings.Contains(src, "notify.AuthMailer") {
		return
	}
	// Feed streams end with their session (notify.Sessions, in the stub).
	const mount = "\tid.Mount(app, \"/auth\")\n"
	if stub, err := os.ReadFile("internal/notify/identity.go"); err == nil && strings.Contains(string(stub), "var Sessions") &&
		strings.Count(src, mount) == 1 {
		src = strings.Replace(src, mount, "\tnotify.Sessions.Store(id) // feed streams end with their session\n"+mount, 1)
	}
	if strings.Count(src, opt) != 1 {
		fmt.Printf("nitrogen: tip — add identity.WithMailer(notify.AuthMailer) to identity.New in %s\n", path)
		return
	}
	src = strings.Replace(src, opt, opt+", identity.WithMailer(notify.AuthMailer)", 1)
	src = addImport(src, fmt.Sprintf("%q", mod+"/internal/notify"))
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: identity: %v\n", err)
		return
	}
	fmt.Println("nitrogen: internal/auth/identity.go sends its e-mails through notify")
}

func patchMainNotify(mod string, sql, ident bool) {
	path := "cmd/server/main.go"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(b)
	if strings.Contains(src, "notify.Setup(") {
		return
	}
	if !strings.Contains(src, "handler.Register(") {
		fmt.Println("nitrogen: tip — call notify.Setup(app, cfg, …) in main")
		return
	}
	if h := fmt.Sprintf("\t%q\n", mod+"/internal/handler"); strings.Contains(src, h) {
		src = strings.Replace(src, h, h+fmt.Sprintf("\t%q\n", mod+"/internal/notify"), 1)
	} else {
		src = addImport(src, fmt.Sprintf("%q", mod+"/internal/notify"))
	}
	args := []string{"app", "cfg"}
	if sql {
		args = append(args, "db")
	}
	if ident {
		re := regexp.MustCompile(`(?m)^(\t)(?:_ = )?auth\.SetupIdentity\(`)
		if !regexp.MustCompile(`(?m)^\t\w+ :?= auth\.SetupIdentity\(`).MatchString(src) || strings.Contains(src, "_ = auth.SetupIdentity(") {
			src = re.ReplaceAllString(src, "${1}id := auth.SetupIdentity(")
		}
		name := "id"
		if v := regexp.MustCompile(`(?m)^\t(\w+) :?= auth\.SetupIdentity\(`).FindStringSubmatch(src); v != nil {
			name = v[1]
		}
		args = append(args, name+".Middleware()")
	}
	call := "\tnotify.Setup(" + strings.Join(args, ", ") + ") // n := … and pass it to your use cases for n.Send\n"
	src = strings.Replace(src, "\thandler.Register(", call+"\thandler.Register(", 1)
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: main: %v\n", err)
		return
	}
	fmt.Println("nitrogen: wired notify.Setup in cmd/server/main.go")
}

// patchRolesNotify declares notifications.manage (chat targets, delivery
// log) in the identity's permission catalog; admin's "*" covers it.
func patchRolesNotify() {
	path := "internal/auth/roles.go"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(b)
	if strings.Contains(src, `"notifications"`) || !strings.Contains(src, "authz.Define(\n") {
		return
	}
	src = strings.Replace(src, "authz.Define(\n", "authz.Define(\n\tauthz.Resource(\"notifications\", \"manage\"),\n", 1)
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "nitrogen: roles: %v\n", err)
		return
	}
	fmt.Println("nitrogen: internal/auth/roles.go + notifications.manage")
}

var notifyTypeRE = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// cmdMakeNotification declares a type in internal/notify/types.go and
// writes its templates: nitrogen make:notification order.shipped --mail --inapp.
func cmdMakeNotification(args []string) {
	usage := "usage: nitrogen make:notification <type> [--mail] [--inapp] [--sms] [--push] [--chat] [--whatsapp] [--category c] [--required]"
	var typ, category string
	var required bool
	var channels []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--mail", "--inapp", "--sms", "--push", "--chat", "--whatsapp":
			channels = append(channels, strings.TrimPrefix(a, "--"))
		case "--required":
			required = true
		case "--category":
			if i+1 < len(args) {
				i++
				category = args[i]
			}
		default:
			if strings.HasPrefix(a, "-") || typ != "" {
				fmt.Fprintln(os.Stderr, usage)
				os.Exit(1)
			}
			typ = a
		}
	}
	if !notifyTypeRE.MatchString(typ) || category != "" && !regexp.MustCompile(`^[a-z][a-z0-9_]*$`).MatchString(category) {
		fmt.Fprintln(os.Stderr, usage+"\n  type: dotted lower case (order.shipped); category: lower case")
		os.Exit(1)
	}
	if len(channels) == 0 {
		channels = []string{"mail", "inapp"}
	}
	path := "internal/notify/types.go"
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "nitrogen: internal/notify/types.go not found — run `nitrogen install notify` first")
		os.Exit(1)
	}
	src := string(b)
	if strings.Contains(src, fmt.Sprintf("nitronotify.Type(%q", typ)) {
		fmt.Printf("nitrogen: %s already declared\n", typ)
		return
	}
	if !strings.Contains(src, notifyTypesMarker) {
		fmt.Fprintf(os.Stderr, "nitrogen: no %q marker in %s — declare the type by hand\n", strings.TrimSpace(notifyTypesMarker), path)
		os.Exit(1)
	}
	names := map[string]string{"mail": "Mail", "inapp": "InApp", "sms": "SMS", "push": "Push", "chat": "Chat", "whatsapp": "WhatsApp"}
	var chs []string
	files := map[string]string{}
	for _, c := range channels {
		chs = append(chs, "nitronotify."+names[c])
		switch c {
		case "mail":
			files["mail.subject.txt"] = typ + " {{.Data.id}}\n"
			files["mail.txt"] = "Hi {{.Recipient.Name}},\n\n" + typ + ": {{.Data.id}}.\n"
		case "inapp", "push":
			files[c+".txt"] = typ + "\n{{.Data.id}}\n"
		case "whatsapp":
			files["whatsapp.txt"] = "{{.Data.id}}\n"
		default:
			files[c+".txt"] = typ + ": {{.Data.id}}\n"
		}
	}
	decl := fmt.Sprintf("\tnitronotify.Type(%q", typ)
	if category != "" {
		decl += fmt.Sprintf(", nitronotify.Category(%q)", category)
	}
	decl += ", nitronotify.Channels(" + strings.Join(chs, ", ") + ")"
	if required {
		decl += ", nitronotify.Required()"
	}
	decl += ",\n\t\tnitronotify.Sample(map[string]any{\"id\": \"x_1\"})),\n"
	src = strings.Replace(src, notifyTypesMarker, decl+notifyTypesMarker, 1)
	for name, body := range files {
		p := filepath.Join("internal/notify/templates", typ, name)
		if _, err := os.Stat(p); err == nil {
			continue
		}
		_ = os.MkdirAll(filepath.Dir(p), 0755)
		if err := writeFile(p, body); err != nil {
			fatalWrite(err)
		}
	}
	if err := writeFileFmt(path, []byte(src), 0644); err != nil {
		fatalWrite(err)
	}
	for _, c := range channels {
		if c == "sms" || c == "push" || c == "whatsapp" {
			fmt.Printf("nitrogen: tip — %s needs its channel in internal/notify/setup.go (notify/twilio, notify/fcm or notify/webpush with WithPush, notify/whatsapp)\n", c)
		}
	}
	fmt.Printf("nitrogen: declared %s in %s; templates in internal/notify/templates/%s (edit them; Sample is the data shape)\n", typ, path, typ)
}
