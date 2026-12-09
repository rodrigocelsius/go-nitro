package identity

import (
	"encoding/json"

	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"
)

func (id *Identity) respondCeremony(c *nitro.Ctx, pc *PasskeyCeremony, err error) error {
	if err != nil {
		return err
	}
	c.SetHeader("Cache-Control", "no-store")
	return c.OK(pc)
}

func (id *Identity) hPasskeyLoginBegin(c *nitro.Ctx) error {
	pc, err := id.BeginPasskeyLogin(c.Context())
	return id.respondCeremony(c, pc, err)
}

func (id *Identity) hPasskeyLoginFinish(c *nitro.Ctx) error {
	in, err := bind[struct {
		Ceremony   string          `json:"ceremony"`
		Credential json.RawMessage `json:"credential"`
		Remember   bool            `json:"remember"`
		Mode       string          `json:"mode"`
	}](c)
	if err != nil {
		return err
	}
	kind, err := id.loginKind(c, in.Mode)
	if err != nil {
		return err
	}
	cr, err := id.LoginPasskey(c.Context(), PasskeyLoginInput{
		Ceremony: in.Ceremony, Response: in.Credential, Remember: in.Remember, Kind: kind,
	}, meta(c))
	if err != nil {
		return err
	}
	return id.respondCredentials(c, cr)
}

func (id *Identity) hPasskeys(c *nitro.Ctx) error {
	list, err := id.Passkeys(c.Context(), PrincipalFrom(c))
	if err != nil {
		return err
	}
	if list == nil {
		list = []*Passkey{}
	}
	return c.OK(nitro.Map{"passkeys": list})
}

func (id *Identity) hPasskeyBegin(c *nitro.Ctx) error {
	pc, err := id.BeginPasskeyRegistration(c.Context(), PrincipalFrom(c))
	return id.respondCeremony(c, pc, err)
}

func (id *Identity) hPasskeyFinish(c *nitro.Ctx) error {
	in, err := bind[struct {
		Ceremony   string          `json:"ceremony"`
		Credential json.RawMessage `json:"credential"`
		Name       string          `json:"name"`
	}](c)
	if err != nil {
		return err
	}
	pk, err := id.FinishPasskeyRegistration(c.Context(), PrincipalFrom(c), in.Ceremony, in.Name, in.Credential, meta(c))
	if err != nil {
		return err
	}
	return c.Created(nitro.Map{"passkey": pk})
}

func (id *Identity) hDeletePasskey(c *nitro.Ctx) error {
	if err := id.DeletePasskey(c.Context(), PrincipalFrom(c), param(c, "id"), meta(c)); err != nil {
		return err
	}
	return c.NoContent()
}
