package identity

import (
	"time"

	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
)

func (id *Identity) mountOrgs(g *nitro.Group, pub, auth nitro.Handler) {
	if !id.noOrgCreation {
		g.Post("/orgs", id.handle(id.hCreateOrg), auth)
	}
	g.Get("/orgs", id.handle(id.hOrgs), auth)
	g.Get("/orgs/deleted", id.handle(id.hDeletedOrgs), auth)
	g.Get("/orgs/:org", id.handle(id.hOrg), auth)
	g.Patch("/orgs/:org", id.handle(id.hRenameOrg), auth)
	g.Delete("/orgs/:org", id.handle(id.hDeleteOrg), auth)
	g.Post("/orgs/:org/restore", id.handle(id.hRestoreOrg), auth)
	g.Get("/orgs/:org/members", id.handle(id.hMembers), auth)
	g.Delete("/orgs/:org/members/:account", id.handle(id.hRemoveMember), auth)
	g.Post("/orgs/:org/members/:account/roles", id.handle(id.hAddMemberRole), auth)
	g.Delete("/orgs/:org/members/:account/roles/:role", id.handle(id.hRemoveMemberRole), auth)
	g.Get("/orgs/:org/invitations", id.handle(id.hInvitations), auth)
	g.Post("/orgs/:org/invitations", id.handle(id.hInvite), auth)
	g.Delete("/orgs/:org/invitations/:id", id.handle(id.hRevokeInvitation), auth)
	g.Get("/orgs/:org/api-keys", id.handle(id.hAPIKeys), auth)
	g.Post("/orgs/:org/api-keys", id.handle(id.hCreateAPIKey), auth)
	g.Delete("/orgs/:org/api-keys/:id", id.handle(id.hRevokeAPIKey), auth)
	g.Post("/invitations/info", id.handle(id.hInvitationInfo), pub)
	g.Post("/invitations/register", id.handle(id.hRegisterInvited), pub)
	g.Post("/invitations/accept", id.handle(id.hAcceptInvitation), auth)
}

func (id *Identity) hCreateOrg(c *nitro.Ctx) error {
	in, err := bind[struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	}](c)
	if err != nil {
		return err
	}
	o, err := id.CreateOrgWith(c.Context(), PrincipalFrom(c), OrgInput{Name: in.Name, Slug: in.Slug}, meta(c))
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"org": o})
}

func (id *Identity) hOrgs(c *nitro.Ctx) error {
	list, err := id.Orgs(c.Context(), PrincipalFrom(c))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"orgs": list})
}

func (id *Identity) hOrg(c *nitro.Ctx) error {
	o, err := id.Org(c.Context(), PrincipalFrom(c), param(c, "org"))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"org": o})
}

func (id *Identity) hRenameOrg(c *nitro.Ctx) error {
	in, err := bind[struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	}](c)
	if err != nil {
		return err
	}
	o, err := id.UpdateOrg(c.Context(), PrincipalFrom(c), param(c, "org"), OrgInput{Name: in.Name, Slug: in.Slug}, meta(c))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"org": o})
}

func (id *Identity) hDeleteOrg(c *nitro.Ctx) error {
	if err := id.DeleteOrg(c.Context(), PrincipalFrom(c), param(c, "org"), meta(c)); err != nil {
		return err
	}
	return c.NoContent()
}

func (id *Identity) hDeletedOrgs(c *nitro.Ctx) error {
	list, err := id.DeletedOrgs(c.Context(), PrincipalFrom(c))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"orgs": list})
}

func (id *Identity) hRestoreOrg(c *nitro.Ctx) error {
	o, err := id.RestoreOrg(c.Context(), PrincipalFrom(c), param(c, "org"), meta(c))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"org": o})
}

func (id *Identity) hMembers(c *nitro.Ctx) error {
	list, err := id.Members(c.Context(), PrincipalFrom(c), param(c, "org"))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"members": list})
}

func (id *Identity) hRemoveMember(c *nitro.Ctx) error {
	if err := id.RemoveMember(c.Context(), PrincipalFrom(c), param(c, "org"), param(c, "account"), meta(c)); err != nil {
		return err
	}
	return c.NoContent()
}

func (id *Identity) hAddMemberRole(c *nitro.Ctx) error {
	in, err := bind[struct {
		Role string `json:"role"`
	}](c)
	if err != nil {
		return err
	}
	if err := id.AddMemberRole(c.Context(), PrincipalFrom(c), param(c, "org"), param(c, "account"), in.Role); err != nil {
		return err
	}
	return c.NoContent()
}

func (id *Identity) hRemoveMemberRole(c *nitro.Ctx) error {
	if err := id.RemoveMemberRole(c.Context(), PrincipalFrom(c), param(c, "org"), param(c, "account"), param(c, "role")); err != nil {
		return err
	}
	return c.NoContent()
}

func (id *Identity) hInvitations(c *nitro.Ctx) error {
	list, err := id.Invitations(c.Context(), PrincipalFrom(c), param(c, "org"))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"invitations": list})
}

func (id *Identity) hInvite(c *nitro.Ctx) error {
	in, err := bind[struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}](c)
	if err != nil {
		return err
	}
	inv, err := id.Invite(c.Context(), PrincipalFrom(c), param(c, "org"), InviteInput{Email: in.Email, Role: in.Role}, meta(c))
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"invitation": inv})
}

func (id *Identity) hRevokeInvitation(c *nitro.Ctx) error {
	if err := id.RevokeInvitation(c.Context(), PrincipalFrom(c), param(c, "org"), param(c, "id")); err != nil {
		return err
	}
	return c.NoContent()
}

func (id *Identity) hAPIKeys(c *nitro.Ctx) error {
	list, err := id.APIKeys(c.Context(), PrincipalFrom(c), param(c, "org"))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"api_keys": list})
}

func (id *Identity) hCreateAPIKey(c *nitro.Ctx) error {
	in, err := bind[struct {
		Name        string     `json:"name"`
		Permissions []string   `json:"permissions"`
		ExpiresAt   *time.Time `json:"expires_at"`
	}](c)
	if err != nil {
		return err
	}
	k, err := id.CreateAPIKey(c.Context(), PrincipalFrom(c), param(c, "org"),
		APIKeyInput{Name: in.Name, Permissions: in.Permissions, ExpiresAt: in.ExpiresAt}, meta(c))
	if err != nil {
		return err
	}
	c.SetHeader("Cache-Control", "no-store")
	return c.Created(nitro.Map{"api_key": k})
}

func (id *Identity) hRevokeAPIKey(c *nitro.Ctx) error {
	if err := id.RevokeAPIKey(c.Context(), PrincipalFrom(c), param(c, "org"), param(c, "id"), meta(c)); err != nil {
		return err
	}
	return c.NoContent()
}

func (id *Identity) hInvitationInfo(c *nitro.Ctx) error {
	in, err := bind[tokenBody](c)
	if err != nil {
		return err
	}
	info, err := id.Invitation(c.Context(), in.Token)
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"invitation": info})
}

func (id *Identity) hRegisterInvited(c *nitro.Ctx) error {
	in, err := bind[struct {
		Token    string `json:"token"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}](c)
	if err != nil {
		return err
	}
	a, err := id.RegisterInvited(c.Context(), RegisterInvitedInput{Token: in.Token, Name: in.Name, Password: in.Password}, meta(c))
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"account": accountView(a, nil)})
}

func (id *Identity) hAcceptInvitation(c *nitro.Ctx) error {
	in, err := bind[tokenBody](c)
	if err != nil {
		return err
	}
	o, err := id.AcceptInvitation(c.Context(), PrincipalFrom(c), in.Token, meta(c))
	if err != nil {
		return err
	}
	return c.OK(nitro.Map{"org": o})
}
