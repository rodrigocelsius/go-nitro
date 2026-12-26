package webhooks

import (
	"context"
	"crypto/ed25519"
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/safehttp"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
)

// Webhooks publishes and delivers webhooks. Build it with New.
type Webhooks struct {
	cfg     Config
	store   Store
	catalog Catalog
	hooks   Hooks
	client  *http.Client
	now     func() time.Time
	log     *slog.Logger
	seal    *sealer
	edKey   ed25519.PrivateKey
	owner   string
	jitter  func() float64 // in [-1, 1)
	breaker *breakers
	wake    chan struct{}
	urlOpts safehttp.Options
	formats map[string]Format
	optErr  error

	runMu   sync.Mutex
	running bool
}

// Option configures New.
type Option func(*Webhooks)

// WithStore sets the persistence (default: NewMemoryStore, for development
// and tests: messages are lost on restart).
func WithStore(s Store) Option { return func(w *Webhooks) { w.store = s } }

// WithCatalog sets the event types the app publishes.
func WithCatalog(c Catalog) Option { return func(w *Webhooks) { w.catalog = c } }

// WithHooks sets the callbacks.
func WithHooks(h Hooks) Option { return func(w *Webhooks) { w.hooks = h } }

// WithClock replaces time.Now (tests).
func WithClock(now func() time.Time) Option { return func(w *Webhooks) { w.now = now } }

// WithHTTPClient replaces the safehttp client. The replacement must keep
// the SSRF protection: build it with safehttp.Client.
func WithHTTPClient(c *http.Client) Option { return func(w *Webhooks) { w.client = c } }

// WithLogger sets the logger (default slog.Default()).
func WithLogger(l *slog.Logger) Option { return func(w *Webhooks) { w.log = l } }

// WithURLOptions sets how endpoint URLs are validated when saved (e.g.
// safehttp.Options.Allow for a partner on a private link). Development
// already allows http:// and private addresses.
func WithURLOptions(o safehttp.Options) Option { return func(w *Webhooks) { w.urlOpts = o } }

// New validates cfg and the options.
func New(cfg Config, opts ...Option) (*Webhooks, error) {
	if err := cfg.defaults(); err != nil {
		return nil, err
	}
	w := &Webhooks{cfg: cfg, catalog: Define(), now: time.Now, log: slog.Default(), wake: make(chan struct{}, 1)}
	for _, o := range opts {
		o(w)
	}
	if err := errors.Join(w.optErr, w.catalog.Err()); err != nil {
		return nil, err
	}
	if w.store == nil {
		w.store = NewMemoryStore()
	}
	if cfg.Development {
		w.urlOpts.AllowHTTP, w.urlOpts.AllowPrivate = true, true
	}
	w.urlOpts.Timeout = cfg.Timeout
	if w.client == nil {
		w.client = safehttp.Client(w.urlOpts)
	}
	s, err := newSealer(cfg.Secret)
	if err != nil {
		return nil, err
	}
	w.seal = s
	if cfg.SigningKey != "" {
		w.edKey, _ = signature.ParseSigningKey(cfg.SigningKey)
	}
	w.owner = dispatcherID()
	if w.jitter == nil {
		w.jitter = func() float64 { return rand.Float64()*2 - 1 } // #nosec G404 -- retry jitter, not a secret
	}
	w.breaker = newBreakers()
	return w, nil
}

func dispatcherID() string {
	host, _ := os.Hostname()
	b := make([]byte, 6)
	_, _ = cryptoRead(b)
	return strings.ToLower(host) + "-" + hex.EncodeToString(b)
}

var cryptoRead = crand.Read

// Catalog returns the declared event types.
func (w *Webhooks) Catalog() Catalog { return w.catalog }

// PublicKey is the whpk_… key receivers verify v1a signatures with; "" when
// Config.SigningKey is not set. GET /event-types shows it too.
func (w *Webhooks) PublicKey() string {
	if w.edKey == nil {
		return ""
	}
	return signature.PublicKeyOf(w.edKey)
}

// Store returns the store (maintenance, custom queries).
func (w *Webhooks) Store() Store { return w.store }

// emit runs Hooks.OnEvent once the transaction in ctx commits.
func (w *Webhooks) emit(ctx context.Context, n Notice) {
	if w.hooks.OnEvent == nil {
		return
	}
	if n.At.IsZero() {
		n.At = w.now()
	}
	domain.AfterCommit(ctx, func(ctx context.Context) {
		defer func() {
			if p := recover(); p != nil {
				w.log.Error("webhooks: OnEvent panicked", "kind", n.Kind, "panic", p)
			}
		}()
		w.hooks.OnEvent(context.WithoutCancel(ctx), n)
	})
}

// notify wakes an idle dispatcher of this process.
func (w *Webhooks) notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func newID() string {
	b := make([]byte, 16)
	_, _ = cryptoRead(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
