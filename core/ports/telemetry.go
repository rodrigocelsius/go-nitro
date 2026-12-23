package ports

import "github.com/rodrigocelsius/go-nitro/core/v3/domain"

// TelemetryProvider provides tracing and metrics.
type TelemetryProvider interface {
	Tracer() domain.Tracer
	Meter() domain.Meter
}
