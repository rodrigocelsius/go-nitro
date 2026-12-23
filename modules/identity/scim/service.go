package scim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	nitrouuid "github.com/rodrigocelsius/go-nitro/core/v3/uuid"
)

// Service provisions organizations' members from SCIM directories.
type Service struct {
	id           *identity.Identity
	store        Store
	rank         []string
	maxResources int
	locks        sync.Map // org → *sync.Mutex
}

// Option customizes New.
type Option func(*Service)

// WithStore sets the Store (default: a MemoryStore).
func WithStore(s Store) Option { return func(sv *Service) { sv.store = s } }

// WithRoles lists the roles provisioning may give, most privileged first:
// a user in several mapped groups gets the first. The owner role cannot
// be one. Required.
func WithRoles(rank ...string) Option {
	return func(sv *Service) { sv.rank = append([]string(nil), rank...) }
}

// WithMaxResources caps an organization's users plus groups (default
// 50000), so a leaked token cannot fill the database.
func WithMaxResources(n int) Option { return func(sv *Service) { sv.maxResources = n } }

// New returns a Service on an Identity with organizations.
func New(id *identity.Identity, opts ...Option) (*Service, error) {
	s := &Service{id: id, maxResources: 50000}
	for _, o := range opts {
		o(s)
	}
	if !id.OrganizationsEnabled() {
		return nil, errors.New("scim: identity needs WithOrganizations")
	}
	if len(s.rank) == 0 {
		return nil, errors.New("scim: WithRoles is required")
	}
	for _, r := range s.rank {
		if r == id.OwnerRole() {
			return nil, fmt.Errorf("scim: the owner role %q is never provisioned", r)
		}
		if !id.Authorizer().HasRole(r) {
			return nil, fmt.Errorf("scim: unknown role %q", r)
		}
	}
	if s.store == nil {
		s.store = NewMemoryStore()
	}
	return s, nil
}

// Roles are the roles provisioning may give, most privileged first.
func (s *Service) Roles() []string { return slices.Clone(s.rank) }

func (s *Service) lock(orgID string) func() {
	v, _ := s.locks.LoadOrStore(orgID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// ── settings (organization administrators) ──────────────────────────────

// Settings is what an administrator changes.
type Settings struct {
	DefaultRole string            `json:"default_role"`
	GroupRoles  map[string]string `json:"group_roles"`
}

func (s *Service) validate(in Settings) error {
	if !slices.Contains(s.rank, in.DefaultRole) {
		return invalid("default_role must be one of " + strings.Join(s.rank, ", "))
	}
	if len(in.GroupRoles) > MaxGroupRoles {
		return invalid(fmt.Sprintf("at most %d mapped groups", MaxGroupRoles))
	}
	seen := map[string]bool{}
	for g, r := range in.GroupRoles {
		k := NameKey(g)
		if k == "" || utf8.RuneCountInString(g) > 128 {
			return invalid("group names have 1 to 128 characters")
		}
		if seen[k] {
			return invalid("group " + g + " is mapped twice")
		}
		seen[k] = true
		if !slices.Contains(s.rank, r) {
			return invalid("the role of group " + g + " must be one of " + strings.Join(s.rank, ", "))
		}
	}
	return nil
}

// Settings returns the organization's provisioning (members.manage);
// ErrNotEnabled when it is off.
func (s *Service) Settings(ctx context.Context, p *identity.Principal, orgID string) (*Config, error) {
	if _, err := s.id.OrgAccess(ctx, p, orgID, identity.PermMembersManage); err != nil {
		return nil, err
	}
	return s.store.Config(ctx, orgID)
}

// Configure turns provisioning on or changes the mapping (members.manage,
// sudo, and the caller must be able to give every role), then applies it
// to the directory's users.
func (s *Service) Configure(ctx context.Context, p *identity.Principal, orgID string, in Settings, m identity.Meta) (*Config, error) {
	if _, err := s.id.OrgAccess(ctx, p, orgID, identity.PermMembersManage); err != nil {
		return nil, err
	}
	if err := s.validate(in); err != nil {
		return nil, err
	}
	roles := []string{in.DefaultRole}
	for _, r := range in.GroupRoles {
		roles = append(roles, r)
	}
	if err := s.id.MayGrant(ctx, p, orgID, true, roles...); err != nil {
		return nil, err
	}
	defer s.lock(orgID)()
	now := s.id.Now()
	c, err := s.store.Config(ctx, orgID)
	if errors.Is(err, ErrNotEnabled) {
		c, err = &Config{OrgID: orgID, CreatedAt: now}, nil
	}
	if err != nil {
		return nil, err
	}
	c.DefaultRole, c.GroupRoles, c.UpdatedAt = in.DefaultRole, in.GroupRoles, now
	if c.GroupRoles == nil {
		c.GroupRoles = map[string]string{}
	}
	if err := s.store.SaveConfig(ctx, c); err != nil {
		return nil, err
	}
	d, err := s.directory(ctx, orgID)
	if err != nil {
		return nil, err
	}
	for uid := range d.users {
		if err := s.sync(ctx, c, d.user(uid), false, m); err != nil {
			return nil, err
		}
	}
	return c.clone(), nil
}

// RotateToken issues the token the identity provider uses; the old one
// stops working (members.manage and sudo; provisioning must be on).
func (s *Service) RotateToken(ctx context.Context, p *identity.Principal, orgID string) (string, *Config, error) {
	if _, err := s.id.OrgAccess(ctx, p, orgID, identity.PermMembersManage); err != nil {
		return "", nil, err
	}
	if err := s.id.MayGrant(ctx, p, orgID, true); err != nil {
		return "", nil, err
	}
	defer s.lock(orgID)()
	c, err := s.store.Config(ctx, orgID)
	if err != nil {
		return "", nil, err
	}
	token, hash := newToken()
	c.TokenHash, c.TokenHint, c.UpdatedAt, c.LastUsedAt = hash, token[len(token)-4:], s.id.Now(), nil
	if err := s.store.SaveConfig(ctx, c); err != nil {
		return "", nil, err
	}
	return token, c.clone(), nil
}

// Disable turns provisioning off and forgets the directory; members stay
// (members.manage).
func (s *Service) Disable(ctx context.Context, p *identity.Principal, orgID string) error {
	if _, err := s.id.OrgAccess(ctx, p, orgID, identity.PermMembersManage); err != nil {
		return err
	}
	defer s.lock(orgID)()
	if _, err := s.store.Config(ctx, orgID); err != nil {
		return err
	}
	return s.store.DeleteOrg(ctx, orgID)
}

// ── the directory (the identity provider, with the token) ─────────────────

// Authenticate returns the configuration of a token; ErrInvalidToken when
// unknown or when its organization is gone.
func (s *Service) Authenticate(ctx context.Context, token string) (*Config, error) {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, tokenPrefix) || len(token) > 200 {
		return nil, ErrInvalidToken
	}
	c, err := s.store.ConfigByToken(ctx, HashToken(token))
	if errors.Is(err, ErrNotFound) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	o, err := s.id.LookupOrg(ctx, c.OrgID)
	if errors.Is(err, identity.ErrNotFound) || err == nil && o.DeletedAt != nil {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	now := s.id.Now()
	if c.LastUsedAt == nil || now.Sub(*c.LastUsedAt) > time.Minute {
		_ = s.store.TouchConfig(ctx, c.OrgID, now)
	}
	return c, nil
}

type userData struct {
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	GivenName   string `json:"given_name,omitempty"`
	FamilyName  string `json:"family_name,omitempty"`
	Active      bool   `json:"active"`
}

type groupData struct {
	Members []string `json:"members"`
}

func decodeUser(r *Resource) User {
	var d userData
	_ = json.Unmarshal(r.Data, &d)
	return User{
		ID: r.ID, ExternalID: r.ExternalID, UserName: r.Name, Email: d.Email, DisplayName: d.DisplayName,
		GivenName: d.GivenName, FamilyName: d.FamilyName, Active: d.Active, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func decodeGroup(r *Resource) (Group, []string) {
	var d groupData
	_ = json.Unmarshal(r.Data, &d)
	return Group{ID: r.ID, ExternalID: r.ExternalID, DisplayName: r.Name, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}, d.Members
}

// directory is an organization's users and groups, loaded together: a
// user's groups and a group's members point to each other.
type directory struct {
	users  map[string]User
	groups map[string]Group
	member map[string][]string // group → user ids
	uorder []string
	gorder []string
}

func (s *Service) directory(ctx context.Context, orgID string) (*directory, error) {
	d := &directory{users: map[string]User{}, groups: map[string]Group{}, member: map[string][]string{}}
	us, err := s.store.Resources(ctx, orgID, KindUser)
	if err != nil {
		return nil, err
	}
	for _, r := range us {
		d.users[r.ID] = decodeUser(r)
		d.uorder = append(d.uorder, r.ID)
	}
	gs, err := s.store.Resources(ctx, orgID, KindGroup)
	if err != nil {
		return nil, err
	}
	for _, r := range gs {
		g, ids := decodeGroup(r)
		d.groups[r.ID] = g
		d.member[r.ID] = ids
		d.gorder = append(d.gorder, r.ID)
	}
	return d, nil
}

func (d *directory) user(id string) User {
	u := d.users[id]
	u.Groups = nil
	for _, gid := range d.gorder {
		if slices.Contains(d.member[gid], id) {
			u.Groups = append(u.Groups, Ref{ID: gid, Display: d.groups[gid].DisplayName})
		}
	}
	return u
}

func (d *directory) group(id string) Group {
	g := d.groups[id]
	g.Members = nil
	for _, uid := range d.member[id] {
		if u, ok := d.users[uid]; ok {
			g.Members = append(g.Members, Ref{ID: uid, Display: u.UserName})
		}
	}
	return g
}

func groupNames(u User) []string {
	out := make([]string, 0, len(u.Groups))
	for _, g := range u.Groups {
		out = append(out, g.Display)
	}
	return out
}

// Page bounds a list: StartIndex is 1-based; Count is at most 200, and 0
// returns only the total (RFC 7644 §3.4.2.4).
type Page struct {
	Filter     string
	StartIndex int
	Count      int
}

func (p Page) bounds(n int) (int, int) {
	start := max(p.StartIndex, 1)
	count := min(max(p.Count, 0), 200)
	lo := min(start-1, n)
	return lo, min(lo+count, n)
}

func match(attr, value string, id, externalID, name string) bool {
	switch attr {
	case "":
		return true
	case "id":
		return id == value
	case "externalId":
		return externalID == value
	default:
		return NameKey(name) == NameKey(value)
	}
}

// Users lists users matching the page's filter; the total ignores paging.
func (s *Service) Users(ctx context.Context, c *Config, pg Page) ([]User, int, error) {
	attr, value, err := ParseFilter(pg.Filter)
	if err != nil {
		return nil, 0, err
	}
	if attr == "displayName" {
		return nil, 0, ErrBadFilter
	}
	d, err := s.directory(ctx, c.OrgID)
	if err != nil {
		return nil, 0, err
	}
	var all []User
	for _, id := range d.uorder {
		u := d.users[id]
		if match(attr, value, u.ID, u.ExternalID, u.UserName) {
			all = append(all, d.user(id))
		}
	}
	lo, hi := pg.bounds(len(all))
	return append([]User{}, all[lo:hi]...), len(all), nil
}

// Groups lists groups matching the page's filter.
func (s *Service) Groups(ctx context.Context, c *Config, pg Page) ([]Group, int, error) {
	attr, value, err := ParseFilter(pg.Filter)
	if err != nil {
		return nil, 0, err
	}
	if attr == "userName" {
		return nil, 0, ErrBadFilter
	}
	d, err := s.directory(ctx, c.OrgID)
	if err != nil {
		return nil, 0, err
	}
	var all []Group
	for _, id := range d.gorder {
		g := d.groups[id]
		if match(attr, value, g.ID, g.ExternalID, g.DisplayName) {
			all = append(all, d.group(id))
		}
	}
	lo, hi := pg.bounds(len(all))
	return append([]Group{}, all[lo:hi]...), len(all), nil
}

// User returns one user.
func (s *Service) User(ctx context.Context, c *Config, id string) (User, error) {
	if _, err := s.store.Resource(ctx, c.OrgID, KindUser, id); err != nil {
		return User{}, err
	}
	d, err := s.directory(ctx, c.OrgID)
	if err != nil {
		return User{}, err
	}
	return d.user(id), nil
}

// Group returns one group.
func (s *Service) Group(ctx context.Context, c *Config, id string) (Group, error) {
	if _, err := s.store.Resource(ctx, c.OrgID, KindGroup, id); err != nil {
		return Group{}, err
	}
	d, err := s.directory(ctx, c.OrgID)
	if err != nil {
		return Group{}, err
	}
	return d.group(id), nil
}

func (s *Service) room(ctx context.Context, orgID string) error {
	n, err := s.store.CountResources(ctx, orgID)
	if err != nil {
		return err
	}
	if n >= s.maxResources {
		return ErrTooMany
	}
	return nil
}

func clean(u *User) error {
	u.UserName = strings.TrimSpace(u.UserName)
	if u.UserName == "" || utf8.RuneCountInString(u.UserName) > 256 {
		return invalid("userName is required, up to 256 characters")
	}
	if len(u.DisplayName) > 256 || len(u.GivenName) > 128 || len(u.FamilyName) > 128 || len(u.ExternalID) > 256 {
		return invalid("an attribute is too long")
	}
	email := identity.NormalizeEmail(u.UserName)
	if email == "" {
		email = identity.NormalizeEmail(u.Email)
	}
	if email == "" {
		return invalid("userName or the primary e-mail must be an e-mail address")
	}
	u.Email = email
	return nil
}

func (s *Service) putUser(ctx context.Context, c *Config, u User, created time.Time) error {
	if err := clean(&u); err != nil {
		return err
	}
	data, _ := json.Marshal(userData{Email: u.Email, DisplayName: u.DisplayName, GivenName: u.GivenName, FamilyName: u.FamilyName, Active: u.Active})
	return s.store.SaveResource(ctx, &Resource{
		ID: u.ID, OrgID: c.OrgID, Kind: KindUser, ExternalID: u.ExternalID, Name: u.UserName, Data: data,
		CreatedAt: created, UpdatedAt: s.id.Now(),
	})
}

// CreateUser provisions a user (unique by userName).
func (s *Service) CreateUser(ctx context.Context, c *Config, u User, m identity.Meta) (User, error) {
	defer s.lock(c.OrgID)()
	if err := s.room(ctx, c.OrgID); err != nil {
		return User{}, err
	}
	u.ID = nitrouuid.NewString()
	if err := s.putUser(ctx, c, u, s.id.Now()); err != nil {
		return User{}, err
	}
	return s.afterUser(ctx, c, u.ID, "", m)
}

// afterUser applies the directory to a user (and to the address it had).
func (s *Service) afterUser(ctx context.Context, c *Config, id, oldEmail string, m identity.Meta) (User, error) {
	d, err := s.directory(ctx, c.OrgID)
	if err != nil {
		return User{}, err
	}
	u := d.user(id)
	if oldEmail != "" && oldEmail != u.Email {
		if err := s.sync(ctx, c, User{Email: oldEmail}, true, m); err != nil {
			return User{}, err
		}
	}
	if err := s.sync(ctx, c, u, false, m); err != nil {
		return User{}, err
	}
	return u, nil
}

// ReplaceUser replaces a user's attributes (PUT).
func (s *Service) ReplaceUser(ctx context.Context, c *Config, id string, u User, m identity.Meta) (User, error) {
	defer s.lock(c.OrgID)()
	cur, err := s.store.Resource(ctx, c.OrgID, KindUser, id)
	if err != nil {
		return User{}, err
	}
	u.ID = id
	if err := s.putUser(ctx, c, u, cur.CreatedAt); err != nil {
		return User{}, err
	}
	return s.afterUser(ctx, c, id, decodeUser(cur).Email, m)
}

// PatchUser applies PATCH operations (deactivation included).
func (s *Service) PatchUser(ctx context.Context, c *Config, id string, ops []PatchOp, m identity.Meta) (User, error) {
	defer s.lock(c.OrgID)()
	cur, err := s.store.Resource(ctx, c.OrgID, KindUser, id)
	if err != nil {
		return User{}, err
	}
	u := decodeUser(cur)
	old := u.Email
	for _, op := range ops {
		if err := patchUser(&u, op); err != nil {
			return User{}, err
		}
	}
	if identity.NormalizeEmail(u.UserName) != "" {
		u.Email = "" // derived again from userName
	}
	if err := s.putUser(ctx, c, u, cur.CreatedAt); err != nil {
		return User{}, err
	}
	return s.afterUser(ctx, c, id, old, m)
}

// DeleteUser removes a user from the directory and its membership.
func (s *Service) DeleteUser(ctx context.Context, c *Config, id string, m identity.Meta) error {
	defer s.lock(c.OrgID)()
	cur, err := s.store.Resource(ctx, c.OrgID, KindUser, id)
	if err != nil {
		return err
	}
	d, err := s.directory(ctx, c.OrgID)
	if err != nil {
		return err
	}
	for _, gid := range d.gorder {
		if ids := d.member[gid]; slices.Contains(ids, id) {
			if err := s.putGroup(ctx, c, d.groups[gid], without(ids, id)); err != nil {
				return err
			}
		}
	}
	if err := s.store.DeleteResource(ctx, c.OrgID, KindUser, id); err != nil {
		return err
	}
	return s.sync(ctx, c, decodeUser(cur), true, m)
}

func without(ids []string, id string) []string {
	out := make([]string, 0, len(ids))
	for _, x := range ids {
		if x != id {
			out = append(out, x)
		}
	}
	return out
}

func (s *Service) putGroup(ctx context.Context, c *Config, g Group, members []string) error {
	data, _ := json.Marshal(groupData{Members: members})
	return s.store.SaveResource(ctx, &Resource{
		ID: g.ID, OrgID: c.OrgID, Kind: KindGroup, ExternalID: g.ExternalID, Name: g.DisplayName,
		Data: data, CreatedAt: g.CreatedAt, UpdatedAt: s.id.Now(),
	})
}

// saveGroup stores a group and applies roles to its old and new members.
func (s *Service) saveGroup(ctx context.Context, c *Config, g Group, members, before []string, m identity.Meta) (Group, error) {
	g.DisplayName = strings.TrimSpace(g.DisplayName)
	if g.DisplayName == "" || utf8.RuneCountInString(g.DisplayName) > 128 || len(g.ExternalID) > 256 {
		return Group{}, invalid("displayName is required, up to 128 characters")
	}
	d, err := s.directory(ctx, c.OrgID)
	if err != nil {
		return Group{}, err
	}
	seen := map[string]bool{}
	var ids []string
	for _, id := range members {
		if seen[id] {
			continue
		}
		if _, ok := d.users[id]; !ok {
			return Group{}, invalid("unknown member " + id)
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if err := s.putGroup(ctx, c, g, ids); err != nil {
		return Group{}, err
	}
	d, err = s.directory(ctx, c.OrgID)
	if err != nil {
		return Group{}, err
	}
	done := map[string]bool{}
	for _, id := range append(slices.Clone(ids), before...) {
		if done[id] {
			continue
		}
		done[id] = true
		if _, ok := d.users[id]; !ok {
			continue
		}
		if err := s.sync(ctx, c, d.user(id), false, m); err != nil {
			return Group{}, err
		}
	}
	return d.group(g.ID), nil
}

// CreateGroup creates a group with members.
func (s *Service) CreateGroup(ctx context.Context, c *Config, g Group, members []string, m identity.Meta) (Group, error) {
	defer s.lock(c.OrgID)()
	if err := s.room(ctx, c.OrgID); err != nil {
		return Group{}, err
	}
	g.ID, g.CreatedAt = nitrouuid.NewString(), s.id.Now()
	return s.saveGroup(ctx, c, g, members, nil, m)
}

// ReplaceGroup replaces a group's name and members (PUT).
func (s *Service) ReplaceGroup(ctx context.Context, c *Config, id string, g Group, members []string, m identity.Meta) (Group, error) {
	defer s.lock(c.OrgID)()
	cur, err := s.store.Resource(ctx, c.OrgID, KindGroup, id)
	if err != nil {
		return Group{}, err
	}
	old, before := decodeGroup(cur)
	g.ID, g.CreatedAt = id, old.CreatedAt
	return s.saveGroup(ctx, c, g, members, before, m)
}

// PatchGroup adds, removes or replaces members, or renames the group.
func (s *Service) PatchGroup(ctx context.Context, c *Config, id string, ops []PatchOp, m identity.Meta) (Group, error) {
	defer s.lock(c.OrgID)()
	cur, err := s.store.Resource(ctx, c.OrgID, KindGroup, id)
	if err != nil {
		return Group{}, err
	}
	g, before := decodeGroup(cur)
	members := slices.Clone(before)
	for _, op := range ops {
		if members, err = patchGroup(&g, members, op); err != nil {
			return Group{}, err
		}
	}
	return s.saveGroup(ctx, c, g, members, before, m)
}

// DeleteGroup removes a group; its members get the roles they have left.
func (s *Service) DeleteGroup(ctx context.Context, c *Config, id string, m identity.Meta) error {
	defer s.lock(c.OrgID)()
	cur, err := s.store.Resource(ctx, c.OrgID, KindGroup, id)
	if err != nil {
		return err
	}
	_, before := decodeGroup(cur)
	if err := s.store.DeleteResource(ctx, c.OrgID, KindGroup, id); err != nil {
		return err
	}
	d, err := s.directory(ctx, c.OrgID)
	if err != nil {
		return err
	}
	for _, uid := range before {
		if _, ok := d.users[uid]; ok {
			if err := s.sync(ctx, c, d.user(uid), false, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// sync makes the membership of a user's address follow the directory.
func (s *Service) sync(ctx context.Context, c *Config, u User, gone bool, m identity.Meta) error {
	if u.Email == "" {
		return nil
	}
	if u.Active && !gone {
		_, err := s.id.ProvisionMember(ctx, c.OrgID, u.Email, c.RoleFor(s.rank, groupNames(u)), m)
		return err
	}
	_, err := s.id.DeprovisionMember(ctx, c.OrgID, u.Email, m)
	return err
}
