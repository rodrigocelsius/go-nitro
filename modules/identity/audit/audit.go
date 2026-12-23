// Package audit records who changed what: a post-middleware writes one
// entry per authenticated request that changes something (POST, PUT,
// PATCH, DELETE), other services send theirs in batches, and an
// organization's administrators (and the platform's) read and export the
// log. Entries never carry request bodies.
package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// Actor types.
const (
	ActorAccount = "account"
	ActorAPIKey  = "api_key"
	// ActorClient: a session delegated to an OAuth client (ClientID).
	ActorClient = "client"
	// ActorAnonymous: an unauthenticated attempt (a failed sign-in).
	ActorAnonymous = "anonymous"
)

// Entry is one audited action.
type Entry struct {
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	Service    string    `json:"service"`
	ActorType  string    `json:"actor_type"`
	ActorID    string    `json:"actor_id,omitempty"`
	ActorEmail string    `json:"actor_email,omitempty"`
	ClientID   string    `json:"client_id,omitempty"`
	// OrgID is the organization acted on ("" = none). Middleware fills it
	// from the path (Org: an id or a slug, resolved when recorded).
	OrgID string `json:"org_id,omitempty"`
	Org   string `json:"-"`
	// Action is the method and the path with the organization and ids
	// replaced ("DELETE /v1/orgs/{org}/api-keys/{id}"), or a name
	// ("auth.login_succeeded").
	Action string `json:"action"`
	// Targets are the ids the path named, in order.
	Targets   []string `json:"targets,omitempty"`
	Status    int      `json:"status"`
	IP        string   `json:"ip,omitempty"`
	UserAgent string   `json:"user_agent,omitempty"`
	RequestID string   `json:"request_id,omitempty"`
}

// Succeeded reports whether the action was done (a 2xx or 3xx).
func (e Entry) Succeeded() bool { return e.Status >= 200 && e.Status < 400 }

// Sink takes entries; Record never blocks the request.
type Sink interface {
	Record(e Entry)
}

var idLike = regexp.MustCompile(`^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|[0-9a-fA-F]{24,}|[a-z]+_[A-Za-z0-9]{12,})$`)

// OrgSegments are the path segments followed by an organization.
var OrgSegments = []string{"orgs", "organizations"}

// Normalize turns a request path into an action path: the segment after
// "orgs" or "organizations" becomes {org} and every id-like segment {id}.
func Normalize(path string) (action, org string, targets []string) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, p := range parts {
		switch {
		case i > 0 && slices.Contains(OrgSegments, parts[i-1]) && p != "":
			org, parts[i] = p, "{org}"
		case idLike.MatchString(p):
			targets = append(targets, p)
			parts[i] = "{id}"
		}
	}
	return "/" + strings.Join(parts, "/"), org, targets
}

// ActorFunc reads who acted; ok false skips the request.
type ActorFunc func(c *nitro.Ctx) (e Entry, ok bool)

// IdentityActor reads the identity principal of the request (sessions,
// API keys, OAuth clients).
func IdentityActor(c *nitro.Ctx) (Entry, bool) {
	p := identity.PrincipalFrom(c)
	if p == nil {
		return Entry{}, false
	}
	return FromPrincipal(p), true
}

// FromPrincipal is the actor part of an entry.
func FromPrincipal(p *identity.Principal) Entry {
	switch {
	case p.Kind == identity.KindAPIKey:
		return Entry{ActorType: ActorAPIKey, ActorID: p.APIKeyID, OrgID: p.TenantID}
	case p.ClientID != "":
		return Entry{ActorType: ActorClient, ActorID: p.AccountID, ActorEmail: p.Email, ClientID: p.ClientID}
	}
	return Entry{ActorType: ActorAccount, ActorID: p.AccountID, ActorEmail: p.Email}
}

// Middleware records every request with an actor that changes something.
// Register it with app.UsePost, so it sees the status the client got.
func Middleware(service string, sink Sink, actor ActorFunc) nitro.Handler {
	if actor == nil {
		actor = IdentityActor
	}
	return func(c *nitro.Ctx) error {
		if sink == nil {
			return nil
		}
		switch c.Method() {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			return nil
		}
		e, ok := actor(c)
		if !ok || e.ActorType == "" {
			return nil
		}
		path, org, targets := Normalize(strings.Clone(c.Path()))
		e.At, e.Service, e.Action, e.Targets = time.Now().UTC(), service, c.Method()+" "+path, targets
		if org != "" {
			e.Org = org
		}
		e.Status = c.FasthttpCtx().Response.StatusCode()
		e.IP, e.UserAgent, e.RequestID = strings.Clone(c.ClientIP()), clip(c.Header("User-Agent"), 256), strings.Clone(c.RequestID())
		sink.Record(e)
		return nil
	}
}

// FromEvent turns an identity event into an entry ("auth.<type>"), for
// Hooks.OnEvent: sign-ins, failures, role and membership changes.
func FromEvent(e identity.Event) Entry {
	out := Entry{
		At: e.At.UTC(), Service: "auth", ActorType: ActorAccount, ActorID: e.AccountID, ActorEmail: e.Email,
		OrgID: e.TenantID, Action: "auth." + string(e.Type), Status: 200, IP: e.IP, UserAgent: clip(e.UserAgent, 256),
	}
	if e.AccountID == "" {
		out.ActorType = ActorAnonymous
	}
	switch e.Type {
	case identity.EventLoginFailed:
		out.Status = 401
	}
	if out.At.IsZero() {
		out.At = time.Now().UTC()
	}
	return out
}

func clip(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.Clone(s)
}

// Batcher queues entries and hands them to Flush in batches, at most every
// second; when the queue is full, entries are dropped with a warning
// rather than slowing requests down. Close flushes what is queued.
type Batcher struct {
	Flush func(ctx context.Context, entries []Entry) error

	once   sync.Once
	ch     chan Entry
	done   chan struct{}
	closed chan struct{}
	mu     sync.Mutex
	shut   bool
}

const queueSize, batchSize = 4096, 200

func (b *Batcher) start() {
	b.once.Do(func() {
		b.ch = make(chan Entry, queueSize)
		b.done, b.closed = make(chan struct{}), make(chan struct{})
		go b.loop()
	})
}

// Record queues an entry.
func (b *Batcher) Record(e Entry) {
	b.start()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.shut {
		return
	}
	select {
	case b.ch <- e:
	default:
		slog.Warn("audit: queue full, entry dropped", "action", e.Action, "actor", e.ActorID)
	}
}

// Close flushes the queue and stops (shutdown).
func (b *Batcher) Close() {
	b.start()
	b.mu.Lock()
	if b.shut {
		b.mu.Unlock()
		return
	}
	b.shut = true
	b.mu.Unlock()
	close(b.done)
	<-b.closed
}

func (b *Batcher) loop() {
	defer close(b.closed)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var pending []Entry
	flush := func() {
		if len(pending) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := b.Flush(ctx, pending); err != nil {
			// Kept for the next tick, up to one queue's worth.
			slog.Warn("audit: flush failed", "entries", len(pending), "error", err)
			if len(pending) > queueSize {
				pending = pending[len(pending)-queueSize:]
			}
			return
		}
		pending = pending[:0]
	}
	for {
		select {
		case e := <-b.ch:
			pending = append(pending, e)
			if len(pending) >= batchSize {
				flush()
			}
		case <-tick.C:
			flush()
		case <-b.done:
			for {
				select {
				case e := <-b.ch:
					pending = append(pending, e)
				default:
					flush()
					return
				}
			}
		}
	}
}

// Client sends entries to another service's ingest endpoint (MountIngest)
// with a bearer token.
func Client(url string, token func(context.Context) (string, error)) *Batcher {
	h := &http.Client{Timeout: 10 * time.Second}
	return &Batcher{Flush: func(ctx context.Context, entries []Entry) error {
		body, err := json.Marshal(map[string]any{"entries": entries})
		if err != nil {
			return err
		}
		t, err := token(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+t)
		res, err := h.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode/100 != 2 {
			return fmt.Errorf("audit: ingest answered %d", res.StatusCode)
		}
		return nil
	}}
}
