package keycloak

import "github.com/rodrigocelsius/go-nitro/core/v3/domain"

func domainUnauthorized(msg string) error {
	return &domain.UnauthorizedError{Message: msg}
}
