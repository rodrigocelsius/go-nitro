package notify

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	"github.com/rodrigocelsius/go-nitro/modules/notify/sqlstore/v3"
	nitronotify "github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"

	"github.com/rodrigocelsius/go-nitro/examples/apps/saas/v3/internal/config"
)

// Setup builds notify, mounts its API and starts the dispatcher (retries,
// digests, preferences). Call n.Send from the use cases.
// Notifications live in the ntf_* tables (created here, idempotent): Send
// inside db.InTx is committed or rolled back with the business change.
func Setup(app *nitro.App, cfg config.Config, db *sqladapter.DB, auth nitro.Handler) *nitronotify.Notify {
	if err := sqlstore.Migrate(context.Background(), db); err != nil {
		log.Fatalf("notify: migrate: %v", err)
	}
	// SMTP_URL / SMTP_FROM; without them e-mails are written to the log.
	sender, err := cfg.Notify.MailSender()
	if err != nil {
		log.Fatalf("notify: %v", err)
	}
	n, err := nitronotify.New(cfg.Notify, nitronotify.WithTypes(Types), nitronotify.WithMail(sender), nitronotify.WithStore(sqlstore.New(db)))
	if err != nil {
		log.Fatalf("notify: %v", err)
	}
	// The signed-in user's feed, preferences, stream (SSE) and devices; the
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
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
