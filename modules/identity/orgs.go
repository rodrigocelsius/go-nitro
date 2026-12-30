package identity

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/identity/v3/authz"
)

// Organization permissions. Declare them with OrgResources and grant them
// to the owner role given to WithOrganizations.
const (
	PermOrgsManage    = "orgs.manage"
	PermMembersManage = "members.manage"
	PermAPIKeysManage = "api_keys.manage"
)

// OrgResources are the authz resources of organizations, for authz.Define:
//
//	perms := authz.Define(append(identity.OrgResources(), authz.Resource("posts", "read", "write"))...)
func OrgResources() []authz.ResourceDef {
	return []authz.ResourceDef{
		authz.Resource("orgs", "manage"),
		authz.Resource("members", "manage"),
		authz.Resource("api_keys", "manage"),
	}
}

const (
	// APIKeyPrefix starts every API key, so secret scanners can spot them
	// (the default of Config.APIKeyPrefix).
	APIKeyPrefix = "nk_"
	// MaxAPIKeys an organization may hold (not revoked).
	MaxAPIKeys = 100
	// MaxInvitations pending in an organization.
	MaxInvitations = 100
	// apiKeyTouchEvery bounds the writes of LastUsedAt.
	apiKeyTouchEvery = time.Minute
	// orgsPerHour an account may create.
	orgsPerHour = 10
)

// Organization errors.
var (
	ErrLastOwner        = newError(http.StatusConflict, "LAST_OWNER", "the organization must keep an owner")
	ErrAlreadyMember    = newError(http.StatusConflict, "ALREADY_MEMBER", "the address already belongs to a member")
	ErrInvitationEmail  = newError(http.StatusForbidden, "INVITATION_EMAIL_MISMATCH", "the invitation was sent to another email address")
	ErrAPIKeyLimit      = newError(http.StatusConflict, "API_KEY_LIMIT", "too many API keys; revoke one first")
	ErrInvitationsLimit = newError(http.StatusConflict, "INVITATION_LIMIT", "too many pending invitations")
	ErrSessionRequired  = newError(http.StatusForbidden, "SESSION_REQUIRED", "API keys cannot use this route")
)

type orgsOptions struct {
	owner string
}

// WithOrganizations turns on organizations: accounts create them, invite
// members by e-mail, give them roles in the organization (its ID is the
// tenant id) and mint API keys for machines. It needs WithAuthorizer with
// OrgResources declared; ownerRole is given to whoever creates an
// organization and must grant orgs.manage, members.manage and
// api_keys.manage. Routes: {prefix}/orgs* and {prefix}/invitations/*.
// Middleware then also accepts API keys (Authorization: Bearer nk_…).
func WithOrganizations(ownerRole string) Option {
	return func(i *Identity) { i.orgs = &orgsOptions{owner: ownerRole} }
}

// WithoutOrgCreation keeps organizations on but does not mount POST
// {prefix}/orgs: accounts cannot create one themselves. Use it when
// organizations are created only by the app (provisioning, a platform
// admin), through Identity.CreateOrg / CreateOrgWith. The other organization
// routes (members, invitations, API keys) stay mounted.
func WithoutOrgCreation() Option {
	return func(i *Identity) { i.noOrgCreation = true }
}

func (id *Identity) validateOrgs() error {
	if id.orgs == nil {
		return nil
	}
	if id.az == nil {
		return errors.New("identity: WithOrganizations needs WithAuthorizer")
	}
	for _, p := range []string{PermOrgsManage, PermMembersManage, PermAPIKeysManage} {
		if !id.az.Permissions().Has(p) {
			return fmt.Errorf("identity: WithOrganizations needs permission %q (add identity.OrgResources() to authz.Define)", p)
		}
	}
	if !id.az.HasRole(id.orgs.owner) {
		return fmt.Errorf("identity: WithOrganizations owner role %q is not defined", id.orgs.owner)
	}
	if !id.az.Subject("", "", "", []string{id.orgs.owner}, nil).CanAll(PermOrgsManage, PermMembersManage, PermAPIKeysManage) {
		return fmt.Errorf("identity: owner role %q must grant %s, %s and %s", id.orgs.owner, PermOrgsManage, PermMembersManage, PermAPIKeysManage)
	}
	return nil
}

func (id *Identity) orgsOn() error {
	if id.orgs == nil {
		return ErrNotFound
	}
	return nil
}

// sessionPrincipal refuses API keys and anonymous callers.
func sessionPrincipal(p *Principal) error {
	if p == nil {
		return ErrUnauthenticated
	}
	if p.Kind == KindAPIKey {
		return ErrSessionRequired
	}
	return nil
}

// orgScope is the caller acting in one organization.
type orgScope struct {
	org     *Organization
	account *Account
	subject *authz.Subject
}

// inOrg loads orgID for the caller, who must belong to it (or hold a
// bypass role); others get ErrNotFound, so ids reveal nothing. The subject
// carries the caller's roles in the organization, whatever tenant the
// session has active.
func (id *Identity) inOrg(ctx context.Context, p *Principal, orgID string) (*orgScope, error) {
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	if err := sessionPrincipal(p); err != nil {
		return nil, err
	}
	if !validTenant(orgID) || orgID == "" {
		return nil, ErrNotFound
	}
	o, err := id.store.OrgByID(ctx, orgID)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, internal(err)
	}
	if o.DeletedAt != nil {
		return nil, ErrNotFound
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	roles, err := id.principalRoles(ctx, a.ID, orgID, p)
	if err != nil {
		return nil, internal(err)
	}
	s := id.az.Subject(a.ID, a.Email, orgID, roles, p.AMR)
	if !s.Bypass() {
		member, err := id.IsMember(ctx, a, orgID)
		if err != nil {
			return nil, internal(err)
		}
		if !member {
			return nil, ErrNotFound
		}
	}
	return &orgScope{org: o, account: a, subject: s}, nil
}

func (sc *orgScope) require(perm string) error {
	if !sc.subject.Can(perm) {
		return ErrForbidden
	}
	return nil
}

func orgName(raw string) (string, error) {
	n, ok := normalizeName(raw)
	if !ok || n == "" {
		return "", invalidInput("name is required, up to 100 characters")
	}
	return n, nil
}

// CreateOrg creates an organization with the caller as its owner; its slug
// is derived from the name (CreateOrgWith chooses one).
func (id *Identity) CreateOrg(ctx context.Context, p *Principal, name string, m Meta) (*Organization, error) {
	return id.CreateOrgWith(ctx, p, OrgInput{Name: name}, m)
}

// Orgs lists the organizations the caller belongs to.
func (id *Identity) Orgs(ctx context.Context, p *Principal) ([]*Organization, error) {
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	if err := sessionPrincipal(p); err != nil {
		return nil, err
	}
	tenants, err := id.store.TenantsOf(ctx, p.AccountID)
	if err != nil {
		return nil, internal(err)
	}
	out := []*Organization{}
	for _, t := range tenants {
		o, err := id.store.OrgByID(ctx, t)
		if errors.Is(err, ErrRecordNotFound) {
			continue // a tenant that is not an organization
		}
		if err != nil {
			return nil, internal(err)
		}
		if o.DeletedAt != nil {
			continue
		}
		out = append(out, o)
	}
	return out, nil
}

// Org returns one of the caller's organizations.
func (id *Identity) Org(ctx context.Context, p *Principal, orgID string) (*Organization, error) {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return nil, err
	}
	return sc.org, nil
}

// RenameOrg changes an organization's name (orgs.manage).
func (id *Identity) RenameOrg(ctx context.Context, p *Principal, orgID, name string, m Meta) (*Organization, error) {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return nil, err
	}
	if err := sc.require(PermOrgsManage); err != nil {
		return nil, err
	}
	if sc.org.Name, err = orgName(name); err != nil {
		return nil, err
	}
	sc.org.UpdatedAt = id.now()
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.UpdateOrg(ctx, sc.org); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventOrgUpdated, AccountID: sc.account.ID, SessionID: p.SessionID, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: sc.org.Name})
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return sc.org, nil
}

// Member is an account of an organization with its roles there.
type Member struct {
	AccountID string   `json:"account_id"`
	Email     string   `json:"email"`
	Name      string   `json:"name"`
	Roles     []string `json:"roles"`
}

// Members lists an organization's members (any member may).
func (id *Identity) Members(ctx context.Context, p *Principal, orgID string) ([]Member, error) {
	if _, err := id.inOrg(ctx, p, orgID); err != nil {
		return nil, err
	}
	return id.members(ctx, orgID)
}

func (id *Identity) members(ctx context.Context, orgID string) ([]Member, error) {
	rows, err := id.store.TenantRoles(ctx, orgID)
	if err != nil {
		return nil, internal(err)
	}
	out := []Member{}
	for _, r := range rows {
		if n := len(out); n > 0 && out[n-1].AccountID == r.AccountID {
			out[n-1].Roles = append(out[n-1].Roles, r.Role)
			continue
		}
		a, err := id.store.AccountByID(ctx, r.AccountID)
		if errors.Is(err, ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, internal(err)
		}
		out = append(out, Member{AccountID: a.ID, Email: a.Email, Name: a.Name, Roles: []string{r.Role}})
	}
	return out, nil
}

// owners counts the holders of the owner role in orgID.
func (id *Identity) owners(ctx context.Context, orgID string) ([]string, error) {
	rows, err := id.store.TenantRoles(ctx, orgID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rows {
		if r.Role == id.orgs.owner {
			out = append(out, r.AccountID)
		}
	}
	return out, nil
}

// AddMemberRole gives a member another role in the organization
// (members.manage; the caller must hold every permission of the role).
func (id *Identity) AddMemberRole(ctx context.Context, p *Principal, orgID, accountID, role string) error {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return err
	}
	if err := sc.require(PermMembersManage); err != nil {
		return err
	}
	// Granting a role is as sensitive as minting an API key: a stolen
	// access token alone must not hand out access.
	if _, err := id.requireSudo(ctx, p); err != nil {
		return err
	}
	if err := id.checkRole(role, orgID); err != nil {
		return err
	}
	if !id.az.Covers(sc.subject, role) {
		return ErrForbidden
	}
	roles, err := id.store.RolesOf(ctx, accountID, orgID)
	if err != nil {
		return internal(err)
	}
	ts, err := id.store.TenantsOf(ctx, accountID)
	if err != nil {
		return internal(err)
	}
	if !slices.Contains(ts, orgID) || len(roles) == 0 {
		return ErrNotFound // new members come through an invitation
	}
	return id.AssignRole(ctx, accountID, role, orgID)
}

// RemoveMemberRole takes a role from a member (members.manage; the caller
// must hold every permission of the role). The last owner stays.
func (id *Identity) RemoveMemberRole(ctx context.Context, p *Principal, orgID, accountID, role string) error {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return err
	}
	if err := sc.require(PermMembersManage); err != nil {
		return err
	}
	if !id.az.HasRole(role) || !id.az.Covers(sc.subject, role) {
		return ErrForbidden
	}
	return id.withOrgLocked(ctx, orgID, func(ctx context.Context) error {
		if role == id.orgs.owner {
			owners, err := id.owners(ctx, orgID)
			if err != nil {
				return internal(err)
			}
			if len(owners) == 1 && owners[0] == accountID {
				return ErrLastOwner
			}
		}
		return id.UnassignRole(ctx, accountID, role, orgID)
	})
}

// withOrgLocked runs fn in a transaction that holds the organization, so
// "is this the last owner?" and the change are one step: a write to its
// row (Postgres keeps the row lock, SQLite its write lock, until the
// commit) and, in this process, a mutex (the memory store).
func (id *Identity) withOrgLocked(ctx context.Context, orgID string, fn func(ctx context.Context) error) error {
	v, _ := id.orgLocks.LoadOrStore(orgID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	return id.store.InTx(ctx, func(ctx context.Context) error {
		o, err := id.store.OrgByID(ctx, orgID)
		if errors.Is(err, ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return internal(err)
		}
		if err := id.store.UpdateOrg(ctx, o); err != nil {
			return internal(err)
		}
		return fn(ctx)
	})
}

// RemoveMember takes every role of an account in the organization. A
// member may leave; removing someone else needs members.manage and every
// permission of their roles. The last owner stays.
func (id *Identity) RemoveMember(ctx context.Context, p *Principal, orgID, accountID string, m Meta) error {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return err
	}
	rows, err := id.store.TenantRoles(ctx, orgID)
	if err != nil {
		return internal(err)
	}
	var roles []string
	for _, r := range rows {
		if r.AccountID == accountID {
			roles = append(roles, r.Role)
		}
	}
	if len(roles) == 0 {
		return ErrNotFound
	}
	if accountID != sc.account.ID {
		if err := sc.require(PermMembersManage); err != nil {
			return err
		}
		for _, r := range roles {
			if !id.az.Covers(sc.subject, r) {
				return ErrForbidden
			}
		}
	}
	return id.removeMember(ctx, orgID, accountID, roles, sc.account.ID, p.SessionID, m)
}

// RemoveMemberFor takes every role of an account in the organization on the
// application's authority (no permission check; see InviteFor). by is the
// account recorded as the remover. The last owner stays (ErrLastOwner);
// ErrNotFound when the account has no role there.
func (id *Identity) RemoveMemberFor(ctx context.Context, orgID, accountID, by string, m Meta) error {
	if err := id.orgsOn(); err != nil {
		return err
	}
	if _, err := id.liveOrg(ctx, orgID); err != nil {
		return err
	}
	rows, err := id.store.TenantRoles(ctx, orgID)
	if err != nil {
		return internal(err)
	}
	var roles []string
	for _, r := range rows {
		if r.AccountID == accountID {
			roles = append(roles, r.Role)
		}
	}
	if len(roles) == 0 {
		return ErrNotFound
	}
	return id.removeMember(ctx, orgID, accountID, roles, by, "", m)
}

// SetMemberRoleFor makes role the only role of a member in the organization,
// on the application's authority (no permission, sudo or role-coverage
// check; see InviteFor). The change is one step: the last owner keeps the
// owner role (ErrLastOwner), also under concurrent changes. ErrNotFound when
// the account is not a member: new members come through an invitation.
func (id *Identity) SetMemberRoleFor(ctx context.Context, orgID, accountID, role string, m Meta) error {
	if err := id.orgsOn(); err != nil {
		return err
	}
	if _, err := id.liveOrg(ctx, orgID); err != nil {
		return err
	}
	if err := id.checkRole(role, orgID); err != nil {
		return err
	}
	err := id.withOrgLocked(ctx, orgID, func(ctx context.Context) error {
		rows, err := id.store.TenantRoles(ctx, orgID)
		if err != nil {
			return err
		}
		var have []string
		owners := 0
		for _, r := range rows {
			if r.Role == id.orgs.owner {
				owners++
			}
			if r.AccountID == accountID {
				have = append(have, r.Role)
			}
		}
		if len(have) == 0 {
			return ErrNotFound
		}
		if role != id.orgs.owner && owners == 1 && slices.Contains(have, id.orgs.owner) {
			return ErrLastOwner
		}
		if !slices.Contains(have, role) {
			if err := id.store.AssignRole(ctx, accountID, role, orgID); err != nil {
				return err
			}
			id.emit(ctx, Event{Type: EventRoleAssigned, AccountID: accountID, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: role})
		}
		for _, r := range have {
			if r == role {
				continue
			}
			if err := id.store.UnassignRole(ctx, accountID, r, orgID); err != nil {
				return err
			}
			id.emit(ctx, Event{Type: EventRoleUnassigned, AccountID: accountID, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: r})
		}
		return nil
	})
	id.azCache.forget(accountID)
	return internal(err)
}

func (id *Identity) removeMember(ctx context.Context, orgID, accountID string, roles []string, by, sessionID string, m Meta) error {
	err := id.withOrgLocked(ctx, orgID, func(ctx context.Context) error {
		if slices.Contains(roles, id.orgs.owner) {
			owners, err := id.owners(ctx, orgID)
			if err != nil {
				return internal(err)
			}
			if len(owners) == 1 {
				return ErrLastOwner
			}
		}
		for _, r := range roles {
			if err := id.store.UnassignRole(ctx, accountID, r, orgID); err != nil {
				return err
			}
		}
		id.emit(ctx, Event{Type: EventMemberRemoved, AccountID: accountID, SessionID: sessionID, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: by})
		return nil
	})
	id.azCache.forget(accountID)
	return internal(err)
}

// soleOwnerOf lists the organizations where the account is the only owner.
func (id *Identity) soleOwnerOf(ctx context.Context, accountID string) ([]string, error) {
	if id.orgs == nil {
		return nil, nil
	}
	tenants, err := id.store.TenantsOf(ctx, accountID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, t := range tenants {
		owners, err := id.owners(ctx, t)
		if err != nil {
			return nil, err
		}
		if len(owners) == 1 && owners[0] == accountID {
			out = append(out, t)
		}
	}
	return out, nil
}
