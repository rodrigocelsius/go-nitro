package identity

import (
	"context"
	"errors"
	"time"
)

// InviteInput invites an e-mail address to an organization with a role.
type InviteInput struct {
	Email string
	Role  string
}

// Invite sends an invitation (members.manage; the caller must hold every
// permission of the role). It replaces a pending invitation to the same
// address and lasts Config.InvitationTTL. Sending is capped per address
// like other e-mails, silently.
func (id *Identity) Invite(ctx context.Context, p *Principal, orgID string, in InviteInput, m Meta) (*Invitation, error) {
	ctx, sp := span(ctx, "invite")
	defer sp.End()
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return nil, err
	}
	if err := sc.require(PermMembersManage); err != nil {
		return nil, err
	}
	// The invitation grants its role when accepted: sudo, as for roles.
	if _, err := id.requireSudo(ctx, p); err != nil {
		return nil, err
	}
	email := NormalizeEmail(in.Email)
	if email == "" {
		return nil, invalidInput("a valid email address is required")
	}
	if err := id.checkRole(in.Role, orgID); err != nil {
		return nil, err
	}
	if !id.az.Covers(sc.subject, in.Role) {
		return nil, ErrForbidden
	}
	return id.invite(ctx, sc.org, sc.account.ID, p.SessionID, email, in.Role, m)
}

// InviteFor sends an invitation on the application's authority: no session,
// permission, sudo or role-coverage check, which the caller has made with
// its own rules (an app with per-user permissions). invitedBy is the
// account recorded as the inviter. Everything else is as in Invite: the
// address must not be a member, pending invitations are capped, a pending
// one to the same address is replaced, and the e-mail goes after commit.
func (id *Identity) InviteFor(ctx context.Context, orgID, invitedBy string, in InviteInput, m Meta) (*Invitation, error) {
	ctx, sp := span(ctx, "invite_for")
	defer sp.End()
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	o, err := id.liveOrg(ctx, orgID)
	if err != nil {
		return nil, err
	}
	email := NormalizeEmail(in.Email)
	if email == "" {
		return nil, invalidInput("a valid email address is required")
	}
	if err := id.checkRole(in.Role, orgID); err != nil {
		return nil, err
	}
	return id.invite(ctx, o, invitedBy, "", email, in.Role, m)
}

func (id *Identity) invite(ctx context.Context, org *Organization, inviter, sessionID, email, role string, m Meta) (*Invitation, error) {
	orgID := org.ID
	if a, err := id.store.AccountByEmail(ctx, email); err == nil {
		if member, err := id.IsMember(ctx, a, orgID); err != nil {
			return nil, internal(err)
		} else if member {
			return nil, ErrAlreadyMember
		}
	} else if !errors.Is(err, ErrRecordNotFound) {
		return nil, internal(err)
	}
	pending, err := id.store.InvitationsOf(ctx, orgID)
	if err != nil {
		return nil, internal(err)
	}
	if len(pending) >= MaxInvitations {
		return nil, ErrInvitationsLimit
	}
	secret := randomToken()
	now := id.now()
	inv := &Invitation{
		ID: newID(), OrgID: orgID, Email: email, Role: role, Hash: hashSecret(secret),
		InvitedBy: inviter, ExpiresAt: now.Add(id.cfg.InvitationTTL), CreatedAt: now,
	}
	send := id.allowMail(ctx, email)
	app, base := "", ""
	if send {
		app, base = id.orgMail(ctx, orgID)
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.CreateInvitation(ctx, inv); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventMemberInvited, AccountID: inviter, SessionID: sessionID, Email: email, IP: m.IP, UserAgent: m.UserAgent, TenantID: orgID, Reason: role})
		if send {
			id.deliverMail(ctx, MailInvitation, mailData{
				App: app, Email: email, Org: org.Name, Role: role,
				Link: linkAt(base, id.cfg.Links.AcceptInvitation, secret), OrgID: orgID,
			})
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return inv, nil
}

// Invitations lists an organization's pending invitations (members.manage).
func (id *Identity) Invitations(ctx context.Context, p *Principal, orgID string) ([]*Invitation, error) {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return nil, err
	}
	if err := sc.require(PermMembersManage); err != nil {
		return nil, err
	}
	list, err := id.store.InvitationsOf(ctx, orgID)
	if err != nil {
		return nil, internal(err)
	}
	if list == nil {
		list = []*Invitation{}
	}
	return list, nil
}

// RevokeInvitation deletes a pending invitation (members.manage).
func (id *Identity) RevokeInvitation(ctx context.Context, p *Principal, orgID, invitationID string) error {
	sc, err := id.inOrg(ctx, p, orgID)
	if err != nil {
		return err
	}
	if err := sc.require(PermMembersManage); err != nil {
		return err
	}
	return id.RevokeInvitationFor(ctx, orgID, invitationID)
}

// RevokeInvitationFor deletes a pending invitation on the application's
// authority (no permission check; see InviteFor).
func (id *Identity) RevokeInvitationFor(ctx context.Context, orgID, invitationID string) error {
	if err := id.orgsOn(); err != nil {
		return err
	}
	err := id.store.DeleteInvitation(ctx, orgID, invitationID)
	if errors.Is(err, ErrRecordNotFound) {
		return ErrNotFound
	}
	return internal(err)
}

// InvitationInfo describes a pending invitation for the accept page.
type InvitationInfo struct {
	Org       string    `json:"org"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	ExpiresAt time.Time `json:"expires_at"`
}

// pendingInvitation finds the live invitation of a token.
func (id *Identity) pendingInvitation(ctx context.Context, token string) (*Invitation, *Organization, error) {
	if err := id.orgsOn(); err != nil {
		return nil, nil, err
	}
	if !validTokenShape(token) {
		return nil, nil, ErrTokenInvalid
	}
	inv, err := id.store.InvitationByHash(ctx, hashSecret(token))
	if errors.Is(err, ErrRecordNotFound) {
		return nil, nil, ErrTokenInvalid
	}
	if err != nil {
		return nil, nil, internal(err)
	}
	if inv.AcceptedAt != nil || !id.now().Before(inv.ExpiresAt) {
		return nil, nil, ErrTokenInvalid
	}
	o, err := id.store.OrgByID(ctx, inv.OrgID)
	if errors.Is(err, ErrRecordNotFound) {
		return nil, nil, ErrTokenInvalid
	}
	if err != nil {
		return nil, nil, internal(err)
	}
	if o.DeletedAt != nil {
		return nil, nil, ErrTokenInvalid
	}
	return inv, o, nil
}

// Invitation describes the invitation of token without using it.
func (id *Identity) Invitation(ctx context.Context, token string) (*InvitationInfo, error) {
	inv, o, err := id.pendingInvitation(ctx, token)
	if err != nil {
		return nil, err
	}
	return &InvitationInfo{Org: o.Name, Email: inv.Email, Role: inv.Role, ExpiresAt: inv.ExpiresAt}, nil
}

// AcceptInvitation adds the caller to the organization with the invited
// role. The caller's verified e-mail must be the invited address.
func (id *Identity) AcceptInvitation(ctx context.Context, p *Principal, token string, m Meta) (*Organization, error) {
	ctx, sp := span(ctx, "accept_invitation")
	defer sp.End()
	if err := id.orgsOn(); err != nil {
		return nil, err
	}
	if err := sessionPrincipal(p); err != nil {
		return nil, err
	}
	inv, o, err := id.pendingInvitation(ctx, token)
	if err != nil {
		return nil, err
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	if a.Email != inv.Email || (!a.EmailVerified() && !id.cfg.SkipEmailVerification) {
		return nil, ErrInvitationEmail
	}
	if err := id.joinOrg(ctx, a, inv, p.SessionID, m); err != nil {
		return nil, err
	}
	return o, nil
}

// joinOrg spends the invitation and gives a its role.
func (id *Identity) joinOrg(ctx context.Context, a *Account, inv *Invitation, sid string, m Meta) error {
	if !id.az.HasRole(inv.Role) {
		return ErrTokenInvalid // the role was removed since
	}
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		won, err := id.store.AcceptInvitation(ctx, inv.ID, id.now())
		if err != nil {
			return err
		}
		if !won {
			return ErrTokenInvalid
		}
		if err := id.store.AssignRole(ctx, a.ID, inv.Role, inv.OrgID); err != nil {
			return err
		}
		id.emit(ctx, Event{Type: EventInvitationUsed, AccountID: a.ID, SessionID: sid, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent, TenantID: inv.OrgID, Reason: inv.Role})
		id.emit(ctx, Event{Type: EventRoleAssigned, AccountID: a.ID, Reason: inv.Role, TenantID: inv.OrgID})
		return nil
	})
	id.azCache.forget(a.ID)
	return internal(err)
}

// RegisterInvitedInput creates an account from an invitation.
type RegisterInvitedInput struct {
	Token    string
	Name     string
	Password string
}

// RegisterInvited creates the invited address's account, verified (the
// invitation proved the address), and accepts the invitation; the user
// then signs in. ErrEmailTaken when the address has an account: sign in
// and accept instead.
func (id *Identity) RegisterInvited(ctx context.Context, in RegisterInvitedInput, m Meta) (*Account, error) {
	ctx, sp := span(ctx, "register_invited")
	defer sp.End()
	inv, _, err := id.pendingInvitation(ctx, in.Token)
	if err != nil {
		return nil, err
	}
	name, ok := normalizeName(in.Name)
	if !ok {
		return nil, invalidInput("name is too long or has invalid characters")
	}
	if err := id.cfg.Password.Check(ctx, in.Password, inv.Email, name); err != nil {
		return nil, err
	}
	pw, _ := NormalizePassword(in.Password)
	hash, err := id.hasher.Hash(pw)
	if err != nil {
		return nil, internal(err)
	}
	now := id.now()
	a := &Account{
		ID: newID(), Email: inv.Email, Name: name, PasswordHash: hash, Status: StatusActive,
		EmailVerifiedAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	err = id.store.InTx(ctx, func(ctx context.Context) error {
		if err := id.store.CreateAccount(ctx, a); err != nil {
			if errors.Is(err, ErrDuplicateEmail) {
				return ErrEmailTaken
			}
			return err
		}
		if id.hooks.OnRegister != nil {
			if err := id.hooks.OnRegister(ctx, a.clone()); err != nil {
				return err
			}
		}
		id.emit(ctx, Event{Type: EventRegistered, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
		id.emit(ctx, Event{Type: EventEmailVerified, AccountID: a.ID, Email: a.Email, IP: m.IP, UserAgent: m.UserAgent})
		return id.joinOrg(ctx, a, inv, "", m)
	})
	if err != nil {
		return nil, internal(err)
	}
	return a, nil
}
