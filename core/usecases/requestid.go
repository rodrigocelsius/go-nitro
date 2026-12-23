package usecases

import "github.com/rodrigocelsius/go-nitro/core/v3/domain"

// RequestIDFromContext returns the request ID stored in the context.
func RequestIDFromContext(c *domain.Ctx) string {
	return c.RequestID()
}
