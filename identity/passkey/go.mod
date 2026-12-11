module github.com/rodrigocelsius/go-nitro/identity/passkey/v2

go 1.26.0

replace (
	github.com/rodrigocelsius/go-nitro/adapters/amqp/v2 => ../../adapters/amqp
	github.com/rodrigocelsius/go-nitro/adapters/auth/bcrypt/v2 => ../../adapters/auth/bcrypt
	github.com/rodrigocelsius/go-nitro/adapters/auth/jwt/v2 => ../../adapters/auth/jwt
	github.com/rodrigocelsius/go-nitro/adapters/auth/keycloak/v2 => ../../adapters/auth/keycloak
	github.com/rodrigocelsius/go-nitro/adapters/auth/oauth2/v2 => ../../adapters/auth/oauth2
	github.com/rodrigocelsius/go-nitro/adapters/auth/oidc/v2 => ../../adapters/auth/oidc
	github.com/rodrigocelsius/go-nitro/adapters/auth/session/v2 => ../../adapters/auth/session
	github.com/rodrigocelsius/go-nitro/adapters/cache/v2 => ../../adapters/cache
	github.com/rodrigocelsius/go-nitro/adapters/fasthttp/v2 => ../../adapters/fasthttp
	github.com/rodrigocelsius/go-nitro/adapters/kafka/v2 => ../../adapters/kafka
	github.com/rodrigocelsius/go-nitro/adapters/nats/v2 => ../../adapters/nats
	github.com/rodrigocelsius/go-nitro/adapters/otel/v2 => ../../adapters/otel
	github.com/rodrigocelsius/go-nitro/adapters/ratelimit/v2 => ../../adapters/ratelimit
	github.com/rodrigocelsius/go-nitro/codegen/openapi/v2 => ../../codegen/openapi
	github.com/rodrigocelsius/go-nitro/domain/v2 => ../../domain
	github.com/rodrigocelsius/go-nitro/identity/v2 => ..
	github.com/rodrigocelsius/go-nitro/pkg/uuid/v2 => ../../pkg/uuid
	github.com/rodrigocelsius/go-nitro/pkg/v2 => ../../pkg
	github.com/rodrigocelsius/go-nitro/ports/v2 => ../../ports
	github.com/rodrigocelsius/go-nitro/queue/v2 => ../../queue
	github.com/rodrigocelsius/go-nitro/resilience/v2 => ../../resilience
	github.com/rodrigocelsius/go-nitro/scheduler/v2 => ../../scheduler
	github.com/rodrigocelsius/go-nitro/usecases/v2 => ../../usecases
)

require (
	github.com/go-webauthn/webauthn v0.18.2
	github.com/rodrigocelsius/go-nitro/identity/v2 v2.4.3
	github.com/rodrigocelsius/go-nitro/pkg/v2 v2.4.3
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/fxamacker/cbor/v2 v2.9.4 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/go-viper/mapstructure/v2 v2.5.0 // indirect
	github.com/go-webauthn/x v0.3.1 // indirect
	github.com/golang-jwt/jwt/v5 v5.4.0 // indirect
	github.com/google/go-tpm v0.9.8 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/molecule-man/go-brrr v1.3.1 // indirect
	github.com/nats-io/nats.go v1.56.0 // indirect
	github.com/nats-io/nkeys v0.4.17 // indirect
	github.com/nats-io/nuid v1.0.1 // indirect
	github.com/philhofer/fwd v1.2.0 // indirect
	github.com/pierrec/lz4/v4 v4.1.15 // indirect
	github.com/rabbitmq/amqp091-go v1.16.0 // indirect
	github.com/redis/go-redis/v9 v9.24.1 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/amqp/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/bcrypt/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/jwt/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/keycloak/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/oauth2/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/oidc/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/session/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/cache/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/fasthttp/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/kafka/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/nats/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/otel/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/codegen/openapi/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/domain/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/pkg/uuid/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/ports/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/queue/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/resilience/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/scheduler/v2 v2.4.3 // indirect
	github.com/rodrigocelsius/go-nitro/usecases/v2 v2.4.3 // indirect
	github.com/segmentio/kafka-go v0.4.51 // indirect
	github.com/tinylib/msgp v1.6.4 // indirect
	github.com/valyala/bytebufferpool v1.0.0 // indirect
	github.com/valyala/fasthttp v1.81.0 // indirect
	github.com/x448/float16 v0.8.4 // indirect
	go.opentelemetry.io/auto/sdk v1.2.1 // indirect
	go.opentelemetry.io/otel v1.47.0 // indirect
	go.opentelemetry.io/otel/exporters/stdout/stdoutmetric v1.47.0 // indirect
	go.opentelemetry.io/otel/exporters/stdout/stdouttrace v1.47.0 // indirect
	go.opentelemetry.io/otel/log v1.47.0 // indirect
	go.opentelemetry.io/otel/metric v1.47.0 // indirect
	go.opentelemetry.io/otel/sdk v1.47.0 // indirect
	go.opentelemetry.io/otel/sdk/metric v1.47.0 // indirect
	go.opentelemetry.io/otel/trace v1.47.0 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/crypto v0.60.0 // indirect
	golang.org/x/net v0.64.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)
