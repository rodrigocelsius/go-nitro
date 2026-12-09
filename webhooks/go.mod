module github.com/rodrigocelsius/go-nitro/webhooks/v2

go 1.26.0

replace (
	github.com/rodrigocelsius/go-nitro/adapters/amqp/v2 => ../adapters/amqp
	github.com/rodrigocelsius/go-nitro/adapters/auth/bcrypt/v2 => ../adapters/auth/bcrypt
	github.com/rodrigocelsius/go-nitro/adapters/auth/jwt/v2 => ../adapters/auth/jwt
	github.com/rodrigocelsius/go-nitro/adapters/auth/keycloak/v2 => ../adapters/auth/keycloak
	github.com/rodrigocelsius/go-nitro/adapters/auth/oauth2/v2 => ../adapters/auth/oauth2
	github.com/rodrigocelsius/go-nitro/adapters/auth/oidc/v2 => ../adapters/auth/oidc
	github.com/rodrigocelsius/go-nitro/adapters/auth/session/v2 => ../adapters/auth/session
	github.com/rodrigocelsius/go-nitro/adapters/cache/v2 => ../adapters/cache
	github.com/rodrigocelsius/go-nitro/adapters/fasthttp/v2 => ../adapters/fasthttp
	github.com/rodrigocelsius/go-nitro/adapters/kafka/v2 => ../adapters/kafka
	github.com/rodrigocelsius/go-nitro/adapters/nats/v2 => ../adapters/nats
	github.com/rodrigocelsius/go-nitro/adapters/otel/v2 => ../adapters/otel
	github.com/rodrigocelsius/go-nitro/adapters/ratelimit/v2 => ../adapters/ratelimit
	github.com/rodrigocelsius/go-nitro/codegen/openapi/v2 => ../codegen/openapi
	github.com/rodrigocelsius/go-nitro/domain/v2 => ../domain
	github.com/rodrigocelsius/go-nitro/identity/v2 => ../identity
	github.com/rodrigocelsius/go-nitro/pkg/uuid/v2 => ../pkg/uuid
	github.com/rodrigocelsius/go-nitro/pkg/v2 => ../pkg
	github.com/rodrigocelsius/go-nitro/ports/v2 => ../ports
	github.com/rodrigocelsius/go-nitro/queue/v2 => ../queue
	github.com/rodrigocelsius/go-nitro/resilience/v2 => ../resilience
	github.com/rodrigocelsius/go-nitro/scheduler/v2 => ../scheduler
	github.com/rodrigocelsius/go-nitro/usecases/v2 => ../usecases
)

require github.com/rodrigocelsius/go-nitro/domain/v2 v2.4.0

require github.com/rodrigocelsius/go-nitro/pkg/uuid/v2 v2.4.0 // indirect
