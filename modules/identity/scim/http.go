package scim

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

const (
	schemaUser   = "urn:ietf:params:scim:schemas:core:2.0:User"
	schemaGroup  = "urn:ietf:params:scim:schemas:core:2.0:Group"
	schemaList   = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	schemaError  = "urn:ietf:params:scim:api:messages:2.0:Error"
	schemaSPC    = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
	schemaRT     = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"
	contentType  = "application/scim+json"
	failedPerMin = 30
)

// Mount serves the SCIM 2.0 API under prefix (e.g. "/scim/v2"), for the
// identity provider with the organization's bearer token:
//
//	GET  {prefix}/ServiceProviderConfig, /ResourceTypes, /Schemas
//	GET|POST {prefix}/Users          GET|PUT|PATCH|DELETE {prefix}/Users/:id
//	GET|POST {prefix}/Groups         GET|PUT|PATCH|DELETE {prefix}/Groups/:id
//
// base is the public URL of prefix, for meta.location (e.g.
// "https://api.example.com/scim/v2").
func (s *Service) Mount(app *nitro.App, prefix, base string) {
	prefix = "/" + strings.Trim(prefix, "/")
	base = strings.TrimRight(base, "/")
	g := app.Group(prefix)
	h := &api{s: s, base: base}
	g.Get("/ServiceProviderConfig", h.wrap(h.spc))
	g.Get("/ResourceTypes", h.wrap(h.resourceTypes))
	g.Get("/Schemas", h.wrap(h.schemas))
	g.Get("/Users", h.wrap(h.listUsers))
	g.Post("/Users", h.wrap(h.createUser))
	g.Get("/Users/:id", h.wrap(h.getUser))
	g.Put("/Users/:id", h.wrap(h.replaceUser))
	g.Patch("/Users/:id", h.wrap(h.patchUser))
	g.Delete("/Users/:id", h.wrap(h.deleteUser))
	g.Get("/Groups", h.wrap(h.listGroups))
	g.Post("/Groups", h.wrap(h.createGroup))
	g.Get("/Groups/:id", h.wrap(h.getGroup))
	g.Put("/Groups/:id", h.wrap(h.replaceGroup))
	g.Patch("/Groups/:id", h.wrap(h.patchGroup))
	g.Delete("/Groups/:id", h.wrap(h.deleteGroup))
}

// MountSettings serves the administrators' endpoints under prefix (e.g.
// "/auth", next to identity's organization routes), signed in:
//
//	GET    {prefix}/orgs/:org/scim         the configuration ({enabled:false} when off)
//	PUT    {prefix}/orgs/:org/scim         turn on or change the mapping (sudo)
//	POST   {prefix}/orgs/:org/scim/token   issue a new token, shown once (sudo)
//	DELETE {prefix}/orgs/:org/scim         turn off
func (s *Service) MountSettings(app *nitro.App, prefix string) {
	prefix = "/" + strings.Trim(prefix, "/")
	if prefix == "/" {
		prefix = ""
	}
	g := app.Group(prefix)
	auth := s.id.Middleware()
	g.Get("/orgs/:org/scim", s.hSettings, auth)
	g.Put("/orgs/:org/scim", s.hConfigure, auth)
	g.Post("/orgs/:org/scim/token", s.hRotate, auth)
	g.Delete("/orgs/:org/scim", s.hDisable, auth)
}

func param(c *nitro.Ctx, name string) string { return strings.Clone(c.Param(name)) }

func meta(c *nitro.Ctx) identity.Meta {
	return identity.Meta{IP: strings.Clone(c.ClientIP()), UserAgent: strings.Clone(c.Header("User-Agent"))}
}

type settingsView struct {
	Enabled bool `json:"enabled"`
	*Config
	Roles []string `json:"roles"`
}

func (s *Service) hSettings(c *nitro.Ctx) error {
	cfg, err := s.Settings(c.Context(), identity.PrincipalFrom(c), param(c, "org"))
	if errors.Is(err, ErrNotEnabled) {
		return c.OK(settingsView{Roles: s.Roles()})
	}
	if err != nil {
		return err
	}
	return c.OK(settingsView{Enabled: true, Config: cfg, Roles: s.Roles()})
}

func (s *Service) hConfigure(c *nitro.Ctx) error {
	var in Settings
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return invalid("the body must be {default_role, group_roles}")
	}
	cfg, err := s.Configure(c.Context(), identity.PrincipalFrom(c), param(c, "org"), in, meta(c))
	if err != nil {
		return err
	}
	return c.OK(settingsView{Enabled: true, Config: cfg, Roles: s.Roles()})
}

func (s *Service) hRotate(c *nitro.Ctx) error {
	token, cfg, err := s.RotateToken(c.Context(), identity.PrincipalFrom(c), param(c, "org"))
	if err != nil {
		return err
	}
	c.SetHeader("Cache-Control", "no-store")
	return c.Created(nitro.Map{"token": token, "settings": settingsView{Enabled: true, Config: cfg, Roles: s.Roles()}})
}

func (s *Service) hDisable(c *nitro.Ctx) error {
	if err := s.Disable(c.Context(), identity.PrincipalFrom(c), param(c, "org")); err != nil {
		return err
	}
	return c.NoContent()
}

// ── the SCIM API ──────────────────────────────────────────────────────────

type api struct {
	s    *Service
	base string
}

type handler func(c *nitro.Ctx, cfg *Config) (int, any, error)

// wrap authenticates the token, throttles failures per IP and writes SCIM
// responses and errors.
func (h *api) wrap(fn handler) nitro.Handler {
	return func(c *nitro.Ctx) error {
		c.SetHeader("Cache-Control", "no-store")
		ctx := c.Context()
		ip := strings.Clone(c.ClientIP())
		lim := h.s.id.Limiter()
		key := "scim-fail:" + ip
		if over, _, err := lim.Exceeded(ctx, key, failedPerMin); err == nil && over {
			return h.fail(c, ErrThrottled)
		}
		auth := c.Header("Authorization")
		token, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok {
			token, ok = strings.CutPrefix(auth, "bearer ")
		}
		var cfg *Config
		var err error = ErrInvalidToken
		if ok {
			cfg, err = h.s.Authenticate(ctx, strings.Clone(token))
		}
		if err != nil {
			if errors.Is(err, ErrInvalidToken) {
				_, _, _ = lim.Allow(ctx, key, failedPerMin, time.Minute)
				c.SetHeader("WWW-Authenticate", `Bearer realm="scim"`)
			}
			return h.fail(c, err)
		}
		status, body, err := fn(c, cfg)
		if err != nil {
			return h.fail(c, err)
		}
		if body == nil {
			return c.Bytes(status, nil)
		}
		raw, err := json.Marshal(body)
		if err != nil {
			return h.fail(c, err)
		}
		return c.Bytes(status, raw, contentType)
	}
}

func (h *api) fail(c *nitro.Ctx, err error) error {
	var se *Error
	var ie *identity.Error
	switch {
	case errors.As(err, &se):
	case errors.As(err, &ie):
		se = &Error{Status: ie.Status, Detail: ie.Message}
		if ie.Status == 400 || ie.Status == 422 {
			se.Status, se.Type = 400, "invalidValue"
		}
	default:
		c.Log().Error("scim: internal error", "error", err.Error())
		se = &Error{Status: 500, Detail: "internal error"}
	}
	body := map[string]any{"schemas": []string{schemaError}, "status": strconv.Itoa(se.Status), "detail": se.Detail}
	if se.Type != "" {
		body["scimType"] = se.Type
	}
	raw, _ := json.Marshal(body)
	return c.Bytes(se.Status, raw, contentType)
}

func page(c *nitro.Ctx) Page {
	pg := Page{Filter: strings.Clone(c.Query("filter")), StartIndex: 1, Count: 100}
	if v, err := strconv.Atoi(c.Query("startIndex")); err == nil {
		pg.StartIndex = v
	}
	if v, err := strconv.Atoi(c.Query("count")); err == nil {
		pg.Count = v
	}
	return pg
}

func list[T any](items []T, total int, pg Page) map[string]any {
	return map[string]any{
		"schemas": []string{schemaList}, "totalResults": total, "startIndex": max(pg.StartIndex, 1),
		"itemsPerPage": len(items), "Resources": items,
	}
}

func decode(c *nitro.Ctx, v any) error {
	if err := json.Unmarshal(c.Body(), v); err != nil {
		return ErrInvalidSyntax
	}
	return nil
}

type metaJSON struct {
	ResourceType string `json:"resourceType"`
	Created      string `json:"created"`
	LastModified string `json:"lastModified"`
	Location     string `json:"location,omitempty"`
}

type refJSON struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
	Ref     string `json:"$ref,omitempty"`
}

type nameJSON struct {
	GivenName  string `json:"givenName,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
	Formatted  string `json:"formatted,omitempty"`
}

type emailJSON struct {
	Value   string `json:"value"`
	Type    string `json:"type,omitempty"`
	Primary any    `json:"primary,omitempty"`
}

type userJSON struct {
	Schemas     []string    `json:"schemas"`
	ID          string      `json:"id"`
	ExternalID  string      `json:"externalId,omitempty"`
	UserName    string      `json:"userName"`
	Name        *nameJSON   `json:"name,omitempty"`
	DisplayName string      `json:"displayName,omitempty"`
	Active      bool        `json:"active"`
	Emails      []emailJSON `json:"emails,omitempty"`
	Groups      []refJSON   `json:"groups"`
	Meta        metaJSON    `json:"meta"`
}

type groupJSON struct {
	Schemas     []string  `json:"schemas"`
	ID          string    `json:"id"`
	ExternalID  string    `json:"externalId,omitempty"`
	DisplayName string    `json:"displayName"`
	Members     []refJSON `json:"members"`
	Meta        metaJSON  `json:"meta"`
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func (h *api) user(u User) userJSON {
	out := userJSON{
		Schemas: []string{schemaUser}, ID: u.ID, ExternalID: u.ExternalID, UserName: u.UserName, DisplayName: u.DisplayName,
		Active: u.Active, Groups: []refJSON{},
		Meta: metaJSON{ResourceType: KindUser, Created: stamp(u.CreatedAt), LastModified: stamp(u.UpdatedAt), Location: h.base + "/Users/" + u.ID},
	}
	if u.GivenName != "" || u.FamilyName != "" {
		out.Name = &nameJSON{GivenName: u.GivenName, FamilyName: u.FamilyName, Formatted: strings.TrimSpace(u.GivenName + " " + u.FamilyName)}
	}
	if u.Email != "" {
		out.Emails = []emailJSON{{Value: u.Email, Type: "work", Primary: true}}
	}
	for _, g := range u.Groups {
		out.Groups = append(out.Groups, refJSON{Value: g.ID, Display: g.Display, Ref: h.base + "/Groups/" + g.ID})
	}
	return out
}

func (h *api) group(g Group) groupJSON {
	out := groupJSON{
		Schemas: []string{schemaGroup}, ID: g.ID, ExternalID: g.ExternalID, DisplayName: g.DisplayName, Members: []refJSON{},
		Meta: metaJSON{ResourceType: KindGroup, Created: stamp(g.CreatedAt), LastModified: stamp(g.UpdatedAt), Location: h.base + "/Groups/" + g.ID},
	}
	for _, m := range g.Members {
		out.Members = append(out.Members, refJSON{Value: m.ID, Display: m.Display, Ref: h.base + "/Users/" + m.ID})
	}
	return out
}

type userIn struct {
	ExternalID  string          `json:"externalId"`
	UserName    string          `json:"userName"`
	DisplayName string          `json:"displayName"`
	Name        nameJSON        `json:"name"`
	Active      json.RawMessage `json:"active"`
	Emails      json.RawMessage `json:"emails"`
}

func (in userIn) user() (User, error) {
	u := User{ExternalID: in.ExternalID, UserName: in.UserName, DisplayName: in.DisplayName,
		GivenName: in.Name.GivenName, FamilyName: in.Name.FamilyName, Active: true}
	if len(in.Active) > 0 && string(in.Active) != "null" {
		b, err := boolOf(in.Active)
		if err != nil {
			return User{}, err
		}
		u.Active = b
	}
	if len(in.Emails) > 0 {
		u.Email = emailOf(in.Emails)
	}
	return u, nil
}

type groupIn struct {
	ExternalID  string    `json:"externalId"`
	DisplayName string    `json:"displayName"`
	Members     []refJSON `json:"members"`
}

func (in groupIn) group() (Group, []string) {
	ids := make([]string, 0, len(in.Members))
	for _, m := range in.Members {
		ids = append(ids, m.Value)
	}
	return Group{ExternalID: in.ExternalID, DisplayName: in.DisplayName}, ids
}

func (h *api) listUsers(c *nitro.Ctx, cfg *Config) (int, any, error) {
	pg := page(c)
	us, total, err := h.s.Users(c.Context(), cfg, pg)
	if err != nil {
		return 0, nil, err
	}
	out := make([]userJSON, 0, len(us))
	for _, u := range us {
		out = append(out, h.user(u))
	}
	return 200, list(out, total, pg), nil
}

func (h *api) getUser(c *nitro.Ctx, cfg *Config) (int, any, error) {
	u, err := h.s.User(c.Context(), cfg, param(c, "id"))
	if err != nil {
		return 0, nil, err
	}
	return 200, h.user(u), nil
}

func (h *api) createUser(c *nitro.Ctx, cfg *Config) (int, any, error) {
	var in userIn
	if err := decode(c, &in); err != nil {
		return 0, nil, err
	}
	u, err := in.user()
	if err != nil {
		return 0, nil, err
	}
	if u, err = h.s.CreateUser(c.Context(), cfg, u, meta(c)); err != nil {
		return 0, nil, err
	}
	c.SetHeader("Location", h.base+"/Users/"+u.ID)
	return 201, h.user(u), nil
}

func (h *api) replaceUser(c *nitro.Ctx, cfg *Config) (int, any, error) {
	var in userIn
	if err := decode(c, &in); err != nil {
		return 0, nil, err
	}
	u, err := in.user()
	if err != nil {
		return 0, nil, err
	}
	if u, err = h.s.ReplaceUser(c.Context(), cfg, param(c, "id"), u, meta(c)); err != nil {
		return 0, nil, err
	}
	return 200, h.user(u), nil
}

type patchIn struct {
	Operations []PatchOp `json:"Operations"`
}

func (h *api) patchUser(c *nitro.Ctx, cfg *Config) (int, any, error) {
	var in patchIn
	if err := decode(c, &in); err != nil {
		return 0, nil, err
	}
	u, err := h.s.PatchUser(c.Context(), cfg, param(c, "id"), in.Operations, meta(c))
	if err != nil {
		return 0, nil, err
	}
	return 200, h.user(u), nil
}

func (h *api) deleteUser(c *nitro.Ctx, cfg *Config) (int, any, error) {
	return 204, nil, h.s.DeleteUser(c.Context(), cfg, param(c, "id"), meta(c))
}

func (h *api) listGroups(c *nitro.Ctx, cfg *Config) (int, any, error) {
	pg := page(c)
	gs, total, err := h.s.Groups(c.Context(), cfg, pg)
	if err != nil {
		return 0, nil, err
	}
	out := make([]groupJSON, 0, len(gs))
	for _, g := range gs {
		out = append(out, h.group(g))
	}
	return 200, list(out, total, pg), nil
}

func (h *api) getGroup(c *nitro.Ctx, cfg *Config) (int, any, error) {
	g, err := h.s.Group(c.Context(), cfg, param(c, "id"))
	if err != nil {
		return 0, nil, err
	}
	return 200, h.group(g), nil
}

func (h *api) createGroup(c *nitro.Ctx, cfg *Config) (int, any, error) {
	var in groupIn
	if err := decode(c, &in); err != nil {
		return 0, nil, err
	}
	g, ids := in.group()
	g, err := h.s.CreateGroup(c.Context(), cfg, g, ids, meta(c))
	if err != nil {
		return 0, nil, err
	}
	c.SetHeader("Location", h.base+"/Groups/"+g.ID)
	return 201, h.group(g), nil
}

func (h *api) replaceGroup(c *nitro.Ctx, cfg *Config) (int, any, error) {
	var in groupIn
	if err := decode(c, &in); err != nil {
		return 0, nil, err
	}
	g, ids := in.group()
	g, err := h.s.ReplaceGroup(c.Context(), cfg, param(c, "id"), g, ids, meta(c))
	if err != nil {
		return 0, nil, err
	}
	return 200, h.group(g), nil
}

func (h *api) patchGroup(c *nitro.Ctx, cfg *Config) (int, any, error) {
	var in patchIn
	if err := decode(c, &in); err != nil {
		return 0, nil, err
	}
	g, err := h.s.PatchGroup(c.Context(), cfg, param(c, "id"), in.Operations, meta(c))
	if err != nil {
		return 0, nil, err
	}
	return 200, h.group(g), nil
}

func (h *api) deleteGroup(c *nitro.Ctx, cfg *Config) (int, any, error) {
	return 204, nil, h.s.DeleteGroup(c.Context(), cfg, param(c, "id"), meta(c))
}

func (h *api) spc(*nitro.Ctx, *Config) (int, any, error) {
	return 200, map[string]any{
		"schemas":        []string{schemaSPC},
		"patch":          map[string]bool{"supported": true},
		"bulk":           map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":         map[string]any{"supported": true, "maxResults": 200},
		"changePassword": map[string]bool{"supported": false},
		"sort":           map[string]bool{"supported": false},
		"etag":           map[string]bool{"supported": false},
		"authenticationSchemes": []map[string]any{{
			"type": "oauthbearertoken", "name": "Bearer token", "description": "The organization's SCIM token", "primary": true,
		}},
		"meta": map[string]string{"resourceType": "ServiceProviderConfig", "location": h.base + "/ServiceProviderConfig"},
	}, nil
}

func (h *api) resourceTypes(*nitro.Ctx, *Config) (int, any, error) {
	rt := func(name, endpoint, schema string) map[string]any {
		return map[string]any{
			"schemas": []string{schemaRT}, "id": name, "name": name, "endpoint": endpoint, "schema": schema,
			"meta": map[string]string{"resourceType": "ResourceType", "location": h.base + "/ResourceTypes/" + name},
		}
	}
	items := []map[string]any{rt(KindUser, "/Users", schemaUser), rt(KindGroup, "/Groups", schemaGroup)}
	return 200, list(items, len(items), Page{StartIndex: 1}), nil
}

func (h *api) schemas(*nitro.Ctx, *Config) (int, any, error) {
	attr := func(name, typ string, required bool) map[string]any {
		return map[string]any{"name": name, "type": typ, "multiValued": false, "required": required,
			"mutability": "readWrite", "returned": "default", "uniqueness": "none"}
	}
	items := []map[string]any{
		{"id": schemaUser, "name": "User", "attributes": []map[string]any{
			attr("userName", "string", true), attr("displayName", "string", false), attr("active", "boolean", false), attr("externalId", "string", false),
		}},
		{"id": schemaGroup, "name": "Group", "attributes": []map[string]any{
			attr("displayName", "string", true), attr("externalId", "string", false),
		}},
	}
	return 200, list(items, len(items), Page{StartIndex: 1}), nil
}
