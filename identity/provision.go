package identity

import (
	"context"
	"errors"
	"slices"
)

// Operations for extensions that manage memberships on an organization's
// behalf (identity/scim, identity/saml): the directory, not a person,
// decides. They check nothing about a caller; the extension authenticates
// the directory and the person who configured it (OrgAccess, MayGrant).

// ProvisionResult says what ProvisionMember did.
type ProvisionResult string

const (
	ProvisionUnchanged ProvisionResult = "unchanged"
	ProvisionInvited   ProvisionResult = "invited"
	ProvisionRoleSet   ProvisionResult = "role_set"
	ProvisionOwner     ProvisionResult = "owner" // owners are left alone
)

// OwnerRole is the organizations' owner role ("" without organizations).
func (id *Identity) OwnerRole() string {
	if id.orgs == nil {
		return ""
	}
	return id.orgs.owner
}

// OrgAccess loads an organization the caller (a session) belongs to and
// holds perm in; ErrNotFound for others, so ids reveal nothing.
func (id *Identity) OrgAccess(ctx context.Context, p *Principal, orgID, perm string) (*Organization, error) {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return nil, err
	}
	if err := sc.require(perm); err != nil {
		return nil, err
	}
	return sc.org.clone(), nil
}

// MayGrant checks that every role exists for organizations and that the
// caller holds all of its permissions in orgID (ErrForbidden otherwise),
// as for an invitation. With sudo, the session must have confirmed the
// password recently (ErrReauthRequired).
func (id *Identity) MayGrant(ctx context.Context, p *Principal, orgID string, sudo bool, roles ...string) error {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return err
	}
	for _, r := range roles {
		if err := id.checkRole(r, orgID); err != nil {
			return err
		}
		if !id.az.Covers(sc.subject, r) {
			return ErrForbidden
		}
	}
	if sudo {
		if _, err := id.requireSudo(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// ProvisionMember makes email a member of orgID holding exactly role: a
// member's other roles are replaced; anyone else is invited (they join by
// accepting, so nobody lands in an organization without consent), and a
// pending invitation with another role is replaced. Owners are left alone.
func (id *Identity) ProvisionMember(ctx context.Context, orgID, email, role string, m Meta) (ProvisionResult, error) {
	if err := id.orgsOn(); err != nil {
		return "", err
	}
	email = NormalizeEmail(email)
	if email == "" {
		return "", invalidInput("a valid email address is required")
	}
	if err := id.checkRole(role, orgID); err != nil {
		return "", err
	}
	o, err := id.liveOrg(ctx, orgID)
	if err != nil {
		return "", err
	}
	a, err := id.store.AccountByEmail(ctx, email)
	if err != nil && !errors.Is(err, ErrRecordNotFound) {
		return "", internal(err)
	}
	if a != nil {
		roles, err := id.store.RolesOf(ctx, a.ID, orgID)
		if err != nil {
			return "", internal(err)
		}
		if len(roles) > 0 {
			return id.setOnlyRole(ctx, o, a, roles, role, m)
		}
	}
	pending, err := id.store.InvitationsOf(ctx, orgID)
	if err != nil {
		return "", internal(err)
	}
	for _, inv := range pending {
		if inv.Email == email && inv.Role == role && id.now().Before(inv.ExpiresAt) {
			return ProvisionUnchanged, nil
		}
	}
	secret := randomToken()
	now := id.now()
	inv := &Invitation{ID: newID(), OrgID: orgID, Email: email, Role: role, Hash: hashSecret(secret),
		ExpiresAt: now.Add(id.cfg.InvitationTTL), CreatedAt: now}
	send := id.allowMail(ctx, email)
	app, base := "", ""
	if send {
		app, base = id.orgMail(ctx, orgID)
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.CreateInvitation(ctx, inv); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventMemberInvited, Email: email, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: role})
		if send {
			id.deliverMail(ctx, MailInvitation, mailData{
				App: app, Email: email, Org: o.Name, Role: role,
				Link: linkAt(base, id.cfg.Links.AcceptInvitation, secret), OrgID: orgID,
			})
		}
		return nil
	})
	if err != nil {
		return "", internal(err)
	}
	return ProvisionInvited, nil
}

func (id *Identity) setOnlyRole(ctx context.Context, o *Organization, a *Account, roles []string, role string, m Meta) (ProvisionResult, error) {
	if slices.Contains(roles, id.orgs.owner) {
		return ProvisionOwner, nil
	}
	if len(roles) == 1 && roles[0] == role {
		return ProvisionUnchanged, nil
	}
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		if !slices.Contains(roles, role) {
			if err := id.store.AssignRole(ctx, a.ID, role, o.ID); err != nil {
				return err
			}
			id.emit(ctx, Event{Type: EventRoleAssigned, AccountID: a.ID, Reason: role, TenantID: o.ID, IP: m.IP, UserAgent: m.UserAgent})
		}
		for _, r := range roles {
			if r == role {
				continue
			}
			if err := id.store.UnassignRole(ctx, a.ID, r, o.ID); err != nil && !errors.Is(err, ErrRecordNotFound) {
				return err
			}
			id.emit(ctx, Event{Type: EventRoleUnassigned, AccountID: a.ID, Reason: r, TenantID: o.ID, IP: m.IP, UserAgent: m.UserAgent})
		}
		return nil
	})
	id.azCache.forget(a.ID)
	if err != nil {
		return "", internal(err)
	}
	return ProvisionRoleSet, nil
}

// DeprovisionMember takes email out of orgID: its pending invitations go
// and a member loses every role there. Owners are left alone (false).
func (id *Identity) DeprovisionMember(ctx context.Context, orgID, email string, m Meta) (bool, error) {
	if err := id.orgsOn(); err != nil {
		return false, err
	}
	email = NormalizeEmail(email)
	if email == "" {
		return false, nil
	}
	if _, err := id.liveOrg(ctx, orgID); err != nil {
		return false, err
	}
	pending, err := id.store.InvitationsOf(ctx, orgID)
	if err != nil {
		return false, internal(err)
	}
	for _, inv := range pending {
		if inv.Email == email {
			if err := id.store.DeleteInvitation(ctx, orgID, inv.ID); err != nil && !errors.Is(err, ErrRecordNotFound) {
				return false, internal(err)
			}
		}
	}
	a, err := id.store.AccountByEmail(ctx, email)
	if errors.Is(err, ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, internal(err)
	}
	removed := false
	err = id.withOrgLocked(ctx, orgID, func(ctx context.Context) error {
		roles, err := id.store.RolesOf(ctx, a.ID, orgID)
		if err != nil {
			return err
		}
		if len(roles) == 0 || slices.Contains(roles, id.orgs.owner) {
			return nil
		}
		for _, r := range roles {
			if err := id.store.UnassignRole(ctx, a.ID, r, orgID); err != nil && !errors.Is(err, ErrRecordNotFound) {
				return err
			}
		}
		removed = true
		id.emit(ctx, Event{Type: EventMemberRemoved, AccountID: a.ID, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: "provisioning"})
		return nil
	})
	id.azCache.forget(a.ID)
	return removed, internal(err)
}

func (id *Identity) liveOrg(ctx context.Context, orgID string) (*Organization, error) {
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
	return o, nil
}
