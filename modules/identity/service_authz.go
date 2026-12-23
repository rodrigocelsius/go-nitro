package identity

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var roleRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// validTenant accepts "" (no tenant) or a printable id up to 128 bytes.
func validTenant(t string) bool {
	return len(t) <= 128 && t == strings.TrimSpace(t) && !strings.ContainsFunc(t, unicode.IsControl)
}

func (id *Identity) checkRole(role, tenantID string) error {
	if !roleRE.MatchString(role) {
		return invalidInput("invalid role")
	}
	if id.az != nil && !id.az.HasRole(role) {
		return invalidInput("unknown role")
	}
	if !validTenant(tenantID) {
		return invalidInput("invalid tenant_id")
	}
	return nil
}

// AssignRole gives the account role, globally (tenantID "") or in a tenant.
// With WithAuthorizer, the role must be defined. Tokens issued before the
// change pick up the new roles at their next request (immediately in this
// process, within SessionCacheTTL in others).
func (id *Identity) AssignRole(ctx context.Context, accountID, role, tenantID string) error {
	return id.changeRole(ctx, accountID, role, tenantID, true)
}

// UnassignRole removes role from the account (globally or in a tenant).
func (id *Identity) UnassignRole(ctx context.Context, accountID, role, tenantID string) error {
	return id.changeRole(ctx, accountID, role, tenantID, false)
}

func (id *Identity) changeRole(ctx context.Context, accountID, role, tenantID string, add bool) error {
	ctx, sp := span(ctx, "change_role")
	defer sp.End()
	if err := id.checkRole(role, tenantID); err != nil {
		return err
	}
	err := id.store.InTx(ctx, func(ctx context.Context) error {
		ev, err := EventRoleAssigned, error(nil)
		if add {
			err = id.store.AssignRole(ctx, accountID, role, tenantID)
		} else {
			ev = EventRoleUnassigned
			err = id.store.UnassignRole(ctx, accountID, role, tenantID)
		}
		if errors.Is(err, ErrRecordNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		id.emit(ctx, Event{Type: ev, AccountID: accountID, Reason: role, TenantID: tenantID})
		return nil
	})
	id.azCache.forget(accountID)
	return internal(err)
}

// RolesOf returns the roles assigned to the account globally and in
// tenantID (MFA-only roles included).
func (id *Identity) RolesOf(ctx context.Context, accountID, tenantID string) ([]string, error) {
	roles, err := id.store.RolesOf(ctx, accountID, tenantID)
	return roles, internal(err)
}

// TenantsOf returns the tenants where the account has a role.
func (id *Identity) TenantsOf(ctx context.Context, accountID string) ([]string, error) {
	ts, err := id.store.TenantsOf(ctx, accountID)
	return ts, internal(err)
}

// IsMember reports whether the account belongs to tenantID:
// Hooks.TenantMember decides when set; otherwise its own TenantID or any
// role in the tenant.
func (id *Identity) IsMember(ctx context.Context, a *Account, tenantID string) (bool, error) {
	if tenantID == "" {
		return false, nil
	}
	if id.hooks.TenantMember != nil {
		return id.hooks.TenantMember(ctx, a.ID, tenantID)
	}
	if a.TenantID == tenantID {
		return true, nil
	}
	ts, err := id.store.TenantsOf(ctx, a.ID)
	return slices.Contains(ts, tenantID), err
}

// SwitchTenant makes tenantID the active tenant of the caller's session ("":
// global roles only). The account must belong to the tenant (IsMember):
// otherwise ErrForbidden. Token sessions get a new access token in the
// returned credentials (the refresh token is unchanged).
func (id *Identity) SwitchTenant(ctx context.Context, p *Principal, tenantID string, m Meta) (*Credentials, error) {
	ctx, sp := span(ctx, "switch_tenant")
	defer sp.End()
	if !validTenant(tenantID) {
		return nil, invalidInput("invalid tenant_id")
	}
	if p != nil && p.ClientID != "" {
		return nil, ErrForbidden // a delegated session stays in its tenant
	}
	a, err := id.account(ctx, p)
	if err != nil {
		return nil, err
	}
	if tenantID != "" {
		ok, err := id.IsMember(ctx, a, tenantID)
		if err != nil {
			return nil, internal(err)
		}
		if !ok {
			return nil, ErrForbidden
		}
	}
	for range 3 {
		s, err := id.currentSession(ctx, p)
		if err != nil {
			return nil, err
		}
		s.TenantID = tenantID
		err = id.store.UpdateSession(ctx, s)
		if errors.Is(err, ErrStaleSession) {
			continue
		}
		if err != nil {
			return nil, internal(err)
		}
		id.cache.forget(s.ID)
		id.emit(ctx, Event{Type: EventTenantSwitched, AccountID: a.ID, SessionID: s.ID, IP: m.IP, UserAgent: m.UserAgent, TenantID: tenantID})
		cr := &Credentials{Kind: s.Kind, Account: a, Session: s}
		if s.Kind == KindToken {
			roles, err := id.sessionRoles(ctx, a.ID, tenantID, s.AMR)
			if err != nil {
				return nil, internal(err)
			}
			if cr.AccessToken, err = id.issueAccess(a, s, roles); err != nil {
				return nil, internal(err)
			}
			cr.ExpiresIn = int(id.cfg.AccessTTL.Seconds())
		}
		return cr, nil
	}
	return nil, internal(ErrStaleSession)
}
