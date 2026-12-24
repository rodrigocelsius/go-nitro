module github.com/rodrigocelsius/go-nitro/codegen/json/routetestdata_invalid/v3

go 1.27.0

require github.com/rodrigocelsius/go-nitro/v3 v3.0.0

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/golang-jwt/jwt/v5 v5.4.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/klauspost/compress v1.21.0 // indirect
	github.com/molecule-man/go-brrr v1.3.2-0.20261101111244-7f3bd1ff320b // indirect
	github.com/nats-io/nats.go v1.56.0 // indirect
	github.com/nats-io/nkeys v0.5.1 // indirect
	github.com/nats-io/nuid v1.0.1 // indirect
	github.com/pierrec/lz4/v4 v4.1.15 // indirect
	github.com/rabbitmq/amqp091-go v1.17.0 // indirect
	github.com/redis/go-redis/v9 v9.24.1 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/amqp/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/bcrypt/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/jwt/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/keycloak/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/oauth2/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/oidc/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/session/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/cache/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/fasthttp/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/kafka/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/nats/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/otel/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/codegen/openapi/v3 v3.0.0 // indirect
	github.com/rodrigocelsius/go-nitro/core/v3 v3.0.0 // indirect
	github.com/segmentio/kafka-go v0.4.51 // indirect
	github.com/valyala/bytebufferpool v1.0.0 // indirect
	github.com/valyala/fasthttp v1.84.0 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/exporters/stdout/stdoutmetric v1.48.0 // indirect
	go.opentelemetry.io/otel/exporters/stdout/stdouttrace v1.48.0 // indirect
	go.opentelemetry.io/otel/log v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/sdk v1.48.0 // indirect
	go.opentelemetry.io/otel/sdk/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace (
	github.com/rodrigocelsius/go-nitro/adapters/amqp/v3 => ../../../adapters/amqp
	github.com/rodrigocelsius/go-nitro/adapters/auth/bcrypt/v3 => ../../../adapters/auth/bcrypt
	github.com/rodrigocelsius/go-nitro/adapters/auth/jwt/v3 => ../../../adapters/auth/jwt
	github.com/rodrigocelsius/go-nitro/adapters/auth/keycloak/v3 => ../../../adapters/auth/keycloak
	github.com/rodrigocelsius/go-nitro/adapters/auth/oauth2/v3 => ../../../adapters/auth/oauth2
	github.com/rodrigocelsius/go-nitro/adapters/auth/oidc/v3 => ../../../adapters/auth/oidc
	github.com/rodrigocelsius/go-nitro/adapters/auth/session/v3 => ../../../adapters/auth/session
	github.com/rodrigocelsius/go-nitro/adapters/cache/v3 => ../../../adapters/cache
	github.com/rodrigocelsius/go-nitro/adapters/fasthttp/v3 => ../../../adapters/fasthttp
	github.com/rodrigocelsius/go-nitro/adapters/kafka/v3 => ../../../adapters/kafka
	github.com/rodrigocelsius/go-nitro/adapters/nats/v3 => ../../../adapters/nats
	github.com/rodrigocelsius/go-nitro/adapters/otel/v3 => ../../../adapters/otel
	github.com/rodrigocelsius/go-nitro/adapters/ratelimit/v3 => ../../../adapters/ratelimit
	github.com/rodrigocelsius/go-nitro/codegen/openapi/v3 => ../../../codegen/openapi
	github.com/rodrigocelsius/go-nitro/core/v3 => ../../../core
	github.com/rodrigocelsius/go-nitro/v3 => ../../../
)
