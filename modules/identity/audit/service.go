package audit

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

// MaxIngest bounds the entries of one ingest request.
const MaxIngest = 1000

// Service keeps the audit log of an identity's organizations.
type Service struct {
	id       *identity.Identity
	store    Store
	readPerm string
	batch    *Batcher
}

// Option customizes New.
type Option func(*Service)

// WithReadPermission is the permission that reads an organization's log
// (default members.manage).
func WithReadPermission(perm string) Option { return func(s *Service) { s.readPerm = perm } }

// New returns a Service on store.
func New(id *identity.Identity, store Store, opts ...Option) *Service {
	s := &Service{id: id, store: store, readPerm: identity.PermMembersManage}
	for _, o := range opts {
		o(s)
	}
	s.batch = &Batcher{Flush: func(ctx context.Context, entries []Entry) error { return s.Record(ctx, "", entries) }}
	return s
}

// Sink records into this Service in the background (Middleware, FromEvent).
func (s *Service) Sink() Sink { return s.batch }

// Close flushes the background queue (shutdown).
func (s *Service) Close() { s.batch.Close() }

// Record keeps entries; service, when set, replaces what they say (a
// service records only as itself). An organization named by slug in the
// path is resolved to its id.
func (s *Service) Record(ctx context.Context, service string, entries []Entry) error {
	orgs := map[string]string{}
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		if service != "" {
			e.Service = service
		}
		if e.At.IsZero() {
			e.At = s.id.Now()
		}
		e.At = e.At.UTC()
		e.ID = nitrouuid.NewString()
		if e.Org != "" {
			oid, ok := orgs[e.Org]
			if !ok {
				if o, err := s.id.LookupOrg(ctx, e.Org); err == nil {
					oid = o.ID
				}
				orgs[e.Org] = oid
			}
			if oid != "" {
				e.OrgID = oid
			}
		}
		e.Service, e.ActorType, e.ActorID, e.ActorEmail = clip(e.Service, 64), clip(e.ActorType, 32), clip(e.ActorID, 128), clip(e.ActorEmail, 320)
		e.ClientID, e.OrgID, e.Action, e.IP = clip(e.ClientID, 128), clip(e.OrgID, 64), clip(e.Action, 512), clip(e.IP, 64)
		e.UserAgent, e.RequestID = clip(e.UserAgent, 256), clip(e.RequestID, 128)
		if len(e.Targets) > 16 {
			e.Targets = e.Targets[:16]
		}
		for i, t := range e.Targets {
			e.Targets[i] = clip(t, 128)
		}
		out = append(out, e)
	}
	return s.store.Append(ctx, out)
}

// Log is an organization's log (the read permission there).
func (s *Service) Log(ctx context.Context, p *identity.Principal, orgID string, q Query) ([]Entry, error) {
	if _, err := s.id.OrgAccess(ctx, p, orgID, s.readPerm); err != nil {
		return nil, err
	}
	q.OrgID = orgID
	return s.store.Query(ctx, q.bounded())
}

// All is the whole platform's log (guard it: MountAdmin).
func (s *Service) All(ctx context.Context, q Query) ([]Entry, error) {
	return s.store.Query(ctx, q.bounded())
}

// Prune drops the entries older than retention; run it periodically.
func (s *Service) Prune(ctx context.Context, retention time.Duration) (int, error) {
	if retention <= 0 {
		return 0, nil
	}
	return s.store.Prune(ctx, s.id.Now().Add(-retention))
}

// ── HTTP ──────────────────────────────────────────────────────────────────

// MountOrg serves an organization's log under prefix (e.g. "/auth"):
//
//	GET {prefix}/orgs/:org/audit   ?actor= &service= &action= &since= &until= (RFC 3339) &limit= &format=json|csv|ndjson
func (s *Service) MountOrg(app *nitro.App, prefix string) {
	g := app.Group(trimPrefix(prefix))
	g.Get("/orgs/:org/audit", s.hOrg, s.id.Middleware())
}

// MountAdmin serves the platform's log at {prefix}/audit to sessions
// holding perm (a global role).
func (s *Service) MountAdmin(app *nitro.App, prefix, perm string) {
	g := app.Group(trimPrefix(prefix), s.id.Middleware(), authz.Can(perm))
	g.Get("/audit", s.hAll)
}

// MountIngest takes other services' entries at path ({entries: [...]},
// at most MaxIngest). authenticate names the calling service; its name
// replaces the entries'.
func (s *Service) MountIngest(app *nitro.App, path string, authenticate func(c *nitro.Ctx) (service string, err error)) {
	app.Post(path, func(c *nitro.Ctx) error {
		service, err := authenticate(c)
		if err != nil {
			return err
		}
		if service == "" {
			return identity.ErrUnauthenticated
		}
		var in struct {
			Entries []Entry `json:"entries"`
		}
		if err := json.Unmarshal(c.Body(), &in); err != nil {
			return httpErr(http.StatusBadRequest, "the body must be {entries: [...]}")
		}
		if len(in.Entries) > MaxIngest {
			return httpErr(http.StatusRequestEntityTooLarge, "too many entries")
		}
		for i := range in.Entries {
			in.Entries[i].OrgID, in.Entries[i].Org = "", in.Entries[i].OrgID // resolved by id or slug
		}
		if err := s.Record(c.Context(), service, in.Entries); err != nil {
			return err
		}
		return c.NoContent()
	})
}

func trimPrefix(p string) string {
	p = "/" + strings.Trim(p, "/")
	if p == "/" {
		return ""
	}
	return p
}

func query(c *nitro.Ctx) (Query, error) {
	q := Query{
		ActorID: strings.Clone(c.Query("actor")), Service: strings.Clone(c.Query("service")),
		ActionPrefix: strings.Clone(c.Query("action")), Limit: c.QueryIntDefault("limit", 100),
	}
	for name, dst := range map[string]*time.Time{"since": &q.Since, "until": &q.Until} {
		if v := c.Query(name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return q, httpErr(http.StatusBadRequest, name+" must be an RFC 3339 time")
			}
			*dst = t
		}
	}
	return q, nil
}

func (s *Service) hOrg(c *nitro.Ctx) error {
	q, err := query(c)
	if err != nil {
		return err
	}
	list, err := s.Log(c.Context(), identity.PrincipalFrom(c), strings.Clone(c.Param("org")), q)
	if err != nil {
		return err
	}
	return respond(c, list)
}

func (s *Service) hAll(c *nitro.Ctx) error {
	q, err := query(c)
	if err != nil {
		return err
	}
	q.OrgID = strings.Clone(c.Query("org"))
	list, err := s.All(c.Context(), q)
	if err != nil {
		return err
	}
	return respond(c, list)
}

var csvHeader = []string{"at", "service", "actor_type", "actor_id", "actor_email", "client_id", "org_id", "action", "targets", "status", "ip", "user_agent", "request_id"}

// cell keeps spreadsheet formulas out of exported values.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func respond(c *nitro.Ctx, list []Entry) error {
	c.SetHeader("Cache-Control", "no-store")
	switch c.Query("format") {
	case "csv":
		rows := make([][]string, 0, len(list))
		for _, e := range list {
			rows = append(rows, []string{
				e.At.Format(time.RFC3339), cell(e.Service), cell(e.ActorType), cell(e.ActorID), cell(e.ActorEmail), cell(e.ClientID),
				cell(e.OrgID), cell(e.Action), cell(strings.Join(e.Targets, " ")), strconv.Itoa(e.Status), cell(e.IP), cell(e.UserAgent), cell(e.RequestID),
			})
		}
		return c.CSV("audit-log.csv", csvHeader, rows)
	case "ndjson":
		var b strings.Builder
		for _, e := range list {
			line, _ := json.Marshal(e)
			b.Write(line)
			b.WriteByte('\n')
		}
		c.SetHeader("Content-Disposition", `attachment; filename="audit-log.ndjson"`)
		return c.Bytes(200, []byte(b.String()), "application/x-ndjson")
	case "", "json":
		return c.OK(nitro.Map{"entries": list})
	}
	return httpErr(http.StatusBadRequest, "format must be json, csv or ndjson")
}

func httpErr(status int, msg string) error {
	return &identity.Error{Status: status, Code: "INVALID_INPUT", Message: msg}
}
