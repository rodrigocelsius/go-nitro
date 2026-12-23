package oauth2

import (
	"context"
	"errors"
	"net/url"
	"strings"

	goauth2 "golang.org/x/oauth2"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

// microsoftConsumers is the tenant of personal Microsoft accounts
// (outlook.com, hotmail.com, live.com), whose e-mail Microsoft verified.
const microsoftConsumers = "9188040d-6c67-4c5b-b112-36a304b66dad"

// Microsoft returns a provider for the Microsoft identity platform (Entra
// ID, personal accounts), OIDC with PKCE. Default scopes: openid, email,
// profile. The endpoints default to the "common" tenant (work, school and
// personal accounts); set Endpoints.AuthURL/TokenURL to
// https://login.microsoftonline.com/{tenant}/oauth2/v2.0/{authorize,token}
// for one directory, and JWKSURL for another cloud.
//
// The user comes from the ID token, checked against the JWKS (RS256),
// client id, expiry and issuer (https://login.microsoftonline.com/{tid}/v2.0).
// Entra lets directory admins set any address as a user's e-mail, so it is
// reported verified only for personal accounts or when the token carries
// xms_edov=true (add the optional claim in the app registration): otherwise
// identity refuses to link by e-mail (the "nOAuth" account takeover).
func Microsoft(cfg domain.OAuthConfig) *Provider {
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"openid", "email", "profile"}
	}
	if cfg.Endpoints.AuthURL == "" {
		cfg.Endpoints.AuthURL = "https://login.microsoftonline.com/common/oauth2/v2.0/authorize"
	}
	if cfg.Endpoints.TokenURL == "" {
		cfg.Endpoints.TokenURL = "https://login.microsoftonline.com/common/oauth2/v2.0/token"
	}
	if cfg.Endpoints.JWKSURL == "" {
		cfg.Endpoints.JWKSURL = "https://login.microsoftonline.com/common/discovery/v2.0/keys"
	}
	issuerBase := "https://login.microsoftonline.com"
	if u, err := url.Parse(cfg.Endpoints.TokenURL); err == nil && u.Host != "" {
		issuerBase = u.Scheme + "://" + u.Host
	}
	v := newIDTokenVerifier(cfg.Endpoints.JWKSURL)
	clientID := cfg.ClientID
	return New("microsoft", cfg, func(ctx context.Context, token *goauth2.Token) (*domain.User, error) {
		raw, _ := token.Extra("id_token").(string)
		c, err := v.verify(ctx, raw, clientID, func(c *idClaims) bool {
			return c.TID != "" && !strings.ContainsAny(c.TID, "/?#") && c.Iss == issuerBase+"/"+c.TID+"/v2.0"
		})
		if err != nil {
			return nil, err
		}
		if c.Email == "" {
			return nil, errors.New("microsoft: the ID token has no email (add the email scope)")
		}
		return &domain.User{
			ID:            c.Sub,
			Email:         c.Email,
			Name:          c.Name,
			EmailVerified: c.TID == microsoftConsumers || bool(c.XmsEdov),
		}, nil
	})
}
