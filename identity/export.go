package identity

import (
	"context"
	"time"

	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
)

// MaxExportEvents bounds the activity an export carries.
const MaxExportEvents = 1000

// AccountExport is a copy of what identity keeps about an account (the
// data subject's right of access, LGPD art. 18 / GDPR art. 15), in plain
// JSON. Secrets (password and token hashes, TOTP and passkey keys) are
// never part of it.
type AccountExport struct {
	ExportedAt    time.Time              `json:"exported_at"`
	Account       AccountView            `json:"account"`
	CreatedAt     time.Time              `json:"created_at"`
	LastSignInAt  *time.Time             `json:"last_sign_in_at,omitempty"`
	Organizations []ExportedOrganization `json:"organizations"`
	Sessions      []SessionView          `json:"sessions"`
	Passkeys      []*Passkey             `json:"passkeys"`
	Identities    []*ExternalIdentity    `json:"identities"`
	// Activity is the account's audit trail, newest first.
	Activity []EventView `json:"activity"`
	// App is what Hooks.OnExportAccount added.
	App any `json:"app,omitempty"`
}

// ExportedOrganization is a membership.
type ExportedOrganization struct {
	ID    string   `json:"id"`
	Slug  string   `json:"slug,omitempty"`
	Name  string   `json:"name"`
	Roles []string `json:"roles"`
}

// ExportAccount copies the caller's data (a session with sudo: a stolen
// access token alone must not carry it away).
func (id *Identity) ExportAccount(ctx context.Context, p *Principal) (*AccountExport, error) {
	ctx, sp := span(ctx, "export_account")
	defer sp.End()
	if err := sessionPrincipal(p); err != nil {
		return nil, err
	}
	if _, err := id.requireSudo(ctx, p); err != nil {
		return nil, err
	}
	a, roles, err := id.Me(ctx, p)
	if err != nil {
		return nil, err
	}
	out := &AccountExport{
		ExportedAt: id.now().UTC(), Account: accountView(a, roles), CreatedAt: a.CreatedAt, LastSignInAt: a.LastSignInAt,
		Organizations: []ExportedOrganization{}, Sessions: []SessionView{}, Activity: []EventView{},
	}
	if id.orgs != nil {
		orgs, err := id.Orgs(ctx, p)
		if err != nil {
			return nil, err
		}
		for _, o := range orgs {
			rs, err := id.store.RolesOf(ctx, a.ID, o.ID)
			if err != nil {
				return nil, internal(err)
			}
			out.Organizations = append(out.Organizations, ExportedOrganization{ID: o.ID, Slug: o.Slug, Name: o.Name, Roles: rs})
		}
	}
	sessions, err := id.store.ListSessions(ctx, a.ID)
	if err != nil {
		return nil, internal(err)
	}
	for _, s := range sessions {
		out.Sessions = append(out.Sessions, sessionView(s, p.SessionID))
	}
	if out.Passkeys, err = id.store.PasskeysOf(ctx, a.ID); err != nil {
		return nil, internal(err)
	}
	if out.Identities, err = id.store.ExternalIdentitiesOf(ctx, a.ID); err != nil {
		return nil, internal(err)
	}
	if out.Passkeys == nil {
		out.Passkeys = []*Passkey{}
	}
	if out.Identities == nil {
		out.Identities = []*ExternalIdentity{}
	}
	events, err := id.store.ListEvents(ctx, a.ID, MaxExportEvents)
	if err != nil {
		return nil, internal(err)
	}
	for _, e := range events {
		out.Activity = append(out.Activity, EventView{Type: string(e.Type), At: e.At, SessionID: e.SessionID, IP: e.IP, UserAgent: e.UserAgent, Reason: e.Reason, TenantID: e.TenantID})
	}
	if id.hooks.OnExportAccount != nil {
		if out.App, err = id.hooks.OnExportAccount(ctx, a.clone()); err != nil {
			return nil, internal(err)
		}
	}
	return out, nil
}

func (id *Identity) hExport(c *nitro.Ctx) error {
	x, err := id.ExportAccount(c.Context(), PrincipalFrom(c))
	if err != nil {
		return err
	}
	c.SetHeader("Cache-Control", "no-store")
	c.SetHeader("Content-Disposition", `attachment; filename="account-export.json"`)
	return c.OK(x)
}
