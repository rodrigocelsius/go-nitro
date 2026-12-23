package identity

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Clock tells the time; tests swap it (identitytest.Clock).
type Clock interface {
	Now() time.Time
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

// Identity is the module: account flows, sessions, tokens and the HTTP API.
// Build it once with New and share it.
type Identity struct {
	orgLocks sync.Map // org id → *sync.Mutex (withOrgLocked)
	checks   signInChecks
	cfg      Config
	store    Store
	limiter  Limiter
	mailer   Mailer
	hasher   Hasher
	clock    Clock
	hooks    Hooks
	log      *slog.Logger
	signer   *signer
	verify   *Verifier
	mails    map[string]map[string]mailTemplate
	cache    *sessionCache
	az       *authz.Authorizer
	azCache  *azCache
	oauth    map[string]nitro.OAuthProvider
	webauthn WebAuthn
	orgs     *orgsOptions
	// noOrgCreation: WithoutOrgCreation (no POST {prefix}/orgs).
	noOrgCreation bool
	keyCache      *apiKeyCache
	scopes        map[string]Scope
	brand         MailBrandFunc

	dummyOnce sync.Once
	dummyHash string

	mailWG sync.WaitGroup
}

// Option customizes New.
type Option func(*Identity)

// WithStore sets the Store (default NewMemoryStore()).
func WithStore(s Store) Option { return func(i *Identity) { i.store = s } }

// WithLimiter sets the Limiter (default NewMemoryLimiter()).
func WithLimiter(l Limiter) Option { return func(i *Identity) { i.limiter = l } }

// WithMailer sets the Mailer (default LogMailer).
func WithMailer(m Mailer) Option { return func(i *Identity) { i.mailer = m } }

// WithHasher sets the password Hasher (default DefaultArgon2id()).
func WithHasher(h Hasher) Option { return func(i *Identity) { i.hasher = h } }

// WithClock sets the Clock (tests).
func WithClock(c Clock) Option { return func(i *Identity) { i.clock = c } }

// WithHooks sets the lifecycle hooks.
func WithHooks(h Hooks) Option { return func(i *Identity) { i.hooks = h } }

// WithAuthorizer plugs role checks into identity: the middleware attaches
// az to each request (authz.Can, authz.From, ResourceGuard), roles marked
// authz.MFARoles only count in second-factor sessions, AssignRole refuses
// undefined roles, GET /me lists the effective permissions and MountAdmin
// becomes available.
func WithAuthorizer(az *authz.Authorizer) Option { return func(i *Identity) { i.az = az } }

// Authorizer returns the Authorizer given to WithAuthorizer (or nil).
func (id *Identity) Authorizer() *authz.Authorizer { return id.az }

// WithLogger sets the logger for delivery failures and hook panics.
func WithLogger(l *slog.Logger) Option { return func(i *Identity) { i.log = l } }

// MailBrand is how an organization's e-mails present the app: its name
// and the front end its links open (a reseller's own console domain).
// Empty fields keep the instance's.
type MailBrand struct {
	App    string
	AppURL string
}

// MailBrandFunc returns the brand of an organization's e-mails.
type MailBrandFunc func(ctx context.Context, orgID string) MailBrand

// WithMailBrand brands the e-mails sent on behalf of an organization
// (invitations): .App and the base of .Link come from brand. An AppURL
// that is not an absolute http(s) URL is ignored.
func WithMailBrand(brand MailBrandFunc) Option { return func(i *Identity) { i.brand = brand } }

// WithMailTemplate overrides the subject and body (text/template, fields
// .App .Name .Email .NewEmail .Link .Code .Provider .Org .Role) of one mail
// kind in one locale.
func WithMailTemplate(locale, kind, subject, body string) Option {
	return func(i *Identity) {
		if i.mails[locale] == nil {
			i.mails[locale] = map[string]mailTemplate{}
		}
		i.mails[locale][kind] = mailTemplate{subject: subject, body: body}
	}
}

// New validates cfg, applies defaults and returns the module.
func New(cfg Config, opts ...Option) (*Identity, error) {
	cfg.applyDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	id := &Identity{cfg: cfg, mails: map[string]map[string]mailTemplate{}}
	for loc, set := range mailTemplates {
		id.mails[loc] = map[string]mailTemplate{}
		for k, t := range set {
			id.mails[loc][k] = t
		}
	}
	for _, o := range opts {
		o(id)
	}
	if id.clock == nil {
		id.clock = wallClock{}
	}
	if id.store == nil {
		id.store = NewMemoryStore()
	}
	if id.limiter == nil {
		id.limiter = newMemoryLimiter(id.clock.Now)
	}
	if id.log == nil {
		id.log = slog.Default()
	}
	if id.mailer == nil {
		if id.cfg.SMTPURL != "" {
			m, err := NewSMTPMailerURL(id.cfg.SMTPURL, id.cfg.MailFrom)
			if err != nil {
				return nil, err
			}
			id.mailer = m
		} else {
			if !id.cfg.Development {
				id.log.Warn("identity: no SMTP_URL; e-mails go to the log only")
			}
			id.mailer = LogMailer{Logger: id.log}
		}
	}
	if id.hasher == nil {
		id.hasher = DefaultArgon2id()
	}
	s, err := newSigner(&id.cfg)
	if err != nil {
		return nil, err
	}
	id.signer = s
	id.verify = s.verifier()
	id.verify.now = id.clock.Now
	id.cache = newSessionCache(id.cfg.SessionCacheTTL)
	id.azCache = newAZCache(id.cfg.SessionCacheTTL)
	id.keyCache = newAPIKeyCache(id.cfg.SessionCacheTTL)
	if err := id.validateOrgs(); err != nil {
		return nil, err
	}
	if err := id.validateScopes(); err != nil {
		return nil, err
	}
	return id, nil
}

// MustNew is New that panics on error (wiring in main).
func MustNew(cfg Config, opts ...Option) *Identity {
	id, err := New(cfg, opts...)
	if err != nil {
		panic(err)
	}
	return id
}

// Config returns the effective configuration (defaults applied).
func (id *Identity) Config() Config { return id.cfg }

// Store returns the Store, e.g. to assign roles.
func (id *Identity) Store() Store { return id.store }

// Verifier validates this module's access tokens (see NewVerifier for other services).
func (id *Identity) Verifier() *Verifier { return id.verify }

// JWKS is the public key document served at /.well-known/jwks.json.
func (id *Identity) JWKS() ([]byte, error) { return id.signer.jwks() }

// Activity returns the caller's newest audit events (Config.Audit), at most limit.
func (id *Identity) Activity(ctx context.Context, p *Principal, limit int) ([]Event, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	ev, err := id.store.ListEvents(ctx, p.AccountID, limit)
	return ev, internal(err)
}

// PruneAudit deletes audit events older than keep (retention policy); run
// it from a scheduled job.
func (id *Identity) PruneAudit(ctx context.Context, keep time.Duration) (int, error) {
	n, err := id.store.PruneEvents(ctx, id.now().Add(-keep))
	return n, internal(err)
}

// span starts an OTEL span for a flow (no personal data in attributes).
func span(ctx context.Context, name string) (context.Context, domain.Span) {
	return domain.DefaultTracer().Start(ctx, "identity."+name)
}

// Flush waits for e-mails being delivered in the background (tests, shutdown).
func (id *Identity) Flush() { id.mailWG.Wait() }

func (id *Identity) now() time.Time { return id.clock.Now().UTC() }

func newID() string { return nitrouuid.NewString() }

// dummy returns a valid hash of a random password, verified when the account
// does not exist so the response time does not reveal it.
func (id *Identity) dummy() string {
	id.dummyOnce.Do(func() {
		h, err := id.hasher.Hash(randomToken())
		if err != nil {
			h = "$argon2id$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0c2FsdA$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g"
		}
		id.dummyHash = h
	})
	return id.dummyHash
}

// Meta describes the request behind a flow.
type Meta struct {
	IP        string
	UserAgent string
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// emit publishes e after the current transaction commits (now, outside one).
func (id *Identity) emit(ctx context.Context, e Event) {
	if e.At.IsZero() {
		e.At = id.now()
	}
	e.UserAgent = clip(e.UserAgent, 512)
	if id.cfg.Audit && e.AccountID != "" {
		if err := id.store.RecordEvent(ctx, e); err != nil {
			id.log.Error("identity: record event", "event", string(e.Type), "err", err)
		}
	}
	if id.hooks.OnEventTx != nil {
		if err := id.hooks.OnEventTx(ctx, e); err != nil {
			id.log.Error("identity: OnEventTx", "event", string(e.Type), "err", err)
		}
	}
	if id.hooks.OnEvent == nil {
		return
	}
	fn := id.hooks.OnEvent
	domain.AfterCommit(ctx, func(ctx context.Context) {
		defer func() {
			if p := recover(); p != nil {
				id.log.Error("identity: OnEvent panicked", "event", string(e.Type), "panic", p)
			}
		}()
		fn(ctx, e)
	})
}

// sendMail renders kind for a and delivers it in the background after the
// current transaction commits.
func (id *Identity) sendMail(ctx context.Context, kind, to, name, link, newEmail string) {
	id.deliverMail(ctx, kind, mailData{App: id.appName(), Name: name, Email: to, NewEmail: newEmail, Link: link})
}

// sendMailCode sends a mail that carries a one-time code next to the link.
func (id *Identity) sendMailCode(ctx context.Context, kind, to, name, link, code string) {
	id.deliverMail(ctx, kind, mailData{App: id.appName(), Name: name, Email: to, Link: link, Code: code})
}

func (id *Identity) deliverMail(ctx context.Context, kind string, d mailData) {
	msg, err := renderMail(id.mails, id.cfg.Locale, kind, d)
	if err != nil {
		id.log.Error("identity: render mail", "kind", kind, "err", err)
		return
	}
	mailer, lg := id.mailer, id.log
	domain.AfterCommit(ctx, func(ctx context.Context) {
		id.mailWG.Add(1)
		go func() {
			defer id.mailWG.Done()
			sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if err := mailer.Send(sendCtx, msg); err != nil {
				lg.Error("identity: send mail", "kind", kind, "err", err)
			}
		}()
	})
}

// orgMail is the app's name and the links' base for an organization's
// e-mails.
func (id *Identity) orgMail(ctx context.Context, orgID string) (app, base string) {
	app, base = id.appName(), id.cfg.AppURL
	if id.brand == nil || orgID == "" {
		return app, base
	}
	b := id.brand(ctx, orgID)
	if n := strings.TrimSpace(b.App); n != "" {
		app = n
	}
	if u, err := url.Parse(b.AppURL); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil {
		base = u.Scheme + "://" + u.Host
	}
	return app, base
}

func (id *Identity) appName() string {
	if id.cfg.AppName != "" {
		return id.cfg.AppName
	}
	return id.cfg.Issuer
}

// allowMail reports whether another mail may go to addr now (silently capped).
func (id *Identity) allowMail(ctx context.Context, addr string) bool {
	ok, _, err := id.limiter.Allow(ctx, "mail:"+addr, id.cfg.MailPerAddress, id.cfg.MailWindow)
	return err == nil && ok
}

// internal wraps unexpected store failures; the HTTP layer answers 500.
func internal(err error) error {
	if err == nil {
		return nil
	}
	var ie *Error
	if errors.As(err, &ie) {
		return err
	}
	return &domain.InternalServerError{Err: err}
}
