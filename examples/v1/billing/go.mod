module github.com/rodrigocelsius/go-nitro/examples/v1/billing/v2

go 1.26.0

replace (
	github.com/rodrigocelsius/go-nitro/adapters/amqp/v2 => ../../../adapters/amqp
	github.com/rodrigocelsius/go-nitro/adapters/auth/bcrypt/v2 => ../../../adapters/auth/bcrypt
	github.com/rodrigocelsius/go-nitro/adapters/auth/jwt/redisrevocation/v2 => ../../../adapters/auth/jwt/redisrevocation
	github.com/rodrigocelsius/go-nitro/adapters/auth/jwt/v2 => ../../../adapters/auth/jwt
	github.com/rodrigocelsius/go-nitro/adapters/auth/keycloak/v2 => ../../../adapters/auth/keycloak
	github.com/rodrigocelsius/go-nitro/adapters/auth/oauth2/v2 => ../../../adapters/auth/oauth2
	github.com/rodrigocelsius/go-nitro/adapters/auth/oidc/v2 => ../../../adapters/auth/oidc
	github.com/rodrigocelsius/go-nitro/adapters/auth/session/v2 => ../../../adapters/auth/session
	github.com/rodrigocelsius/go-nitro/adapters/cache/v2 => ../../../adapters/cache
	github.com/rodrigocelsius/go-nitro/adapters/fasthttp/v2 => ../../../adapters/fasthttp
	github.com/rodrigocelsius/go-nitro/adapters/kafka/v2 => ../../../adapters/kafka
	github.com/rodrigocelsius/go-nitro/adapters/log/v2 => ../../../adapters/log
	github.com/rodrigocelsius/go-nitro/adapters/nats/v2 => ../../../adapters/nats
	github.com/rodrigocelsius/go-nitro/adapters/otel/v2 => ../../../adapters/otel
	github.com/rodrigocelsius/go-nitro/adapters/ratelimit/v2 => ../../../adapters/ratelimit
	github.com/rodrigocelsius/go-nitro/benchmarks => ../../../benchmarks
	github.com/rodrigocelsius/go-nitro/billing/sqlstore/v2 => ../../../billing/sqlstore
	github.com/rodrigocelsius/go-nitro/billing/v2 => ../../../billing
	github.com/rodrigocelsius/go-nitro/blinq/provider/elastic/client/v2 => ../../../blinq/provider/elastic/client
	github.com/rodrigocelsius/go-nitro/blinq/provider/mongo/driver/v2 => ../../../blinq/provider/mongo/driver
	github.com/rodrigocelsius/go-nitro/blinq/v2 => ../../../blinq
	github.com/rodrigocelsius/go-nitro/codegen/ast/v2 => ../../../codegen/ast
	github.com/rodrigocelsius/go-nitro/codegen/blinq/v2 => ../../../codegen/blinq
	github.com/rodrigocelsius/go-nitro/codegen/controller/v2 => ../../../codegen/controller
	github.com/rodrigocelsius/go-nitro/codegen/data/v2 => ../../../codegen/data
	github.com/rodrigocelsius/go-nitro/codegen/dto/v2 => ../../../codegen/dto
	github.com/rodrigocelsius/go-nitro/codegen/json/v2 => ../../../codegen/json
	github.com/rodrigocelsius/go-nitro/codegen/migration/v2 => ../../../codegen/migration
	github.com/rodrigocelsius/go-nitro/codegen/openapi/v2 => ../../../codegen/openapi
	github.com/rodrigocelsius/go-nitro/codegen/router/v2 => ../../../codegen/router
	github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v2 => ../../../data/adapter/pgx
	github.com/rodrigocelsius/go-nitro/data/adapter/sql/v2 => ../../../data/adapter/sql
	github.com/rodrigocelsius/go-nitro/data/gateway/v2 => ../../../data/gateway
	github.com/rodrigocelsius/go-nitro/data/repository/v2 => ../../../data/repository
	github.com/rodrigocelsius/go-nitro/domain/v2 => ../../../domain
	github.com/rodrigocelsius/go-nitro/identity/sqlstore/v2 => ../../../identity/sqlstore
	github.com/rodrigocelsius/go-nitro/identity/v2 => ../../../identity
	github.com/rodrigocelsius/go-nitro/internal/stress/v2 => ../../../internal/stress
	github.com/rodrigocelsius/go-nitro/json/gen/proto_nested/v2 => ../../../codegen/json/proto_nested
	github.com/rodrigocelsius/go-nitro/json/gen/routetestdata/v2 => ../../../codegen/json/routetestdata
	github.com/rodrigocelsius/go-nitro/json/gen/routetestdata_invalid/v2 => ../../../codegen/json/routetestdata_invalid
	github.com/rodrigocelsius/go-nitro/json/runtime/v2 => ../../../codegen/json/runtime
	github.com/rodrigocelsius/go-nitro/notify/sqlstore/v2 => ../../../notify/sqlstore
	github.com/rodrigocelsius/go-nitro/notify/v2 => ../../../notify
	github.com/rodrigocelsius/go-nitro/pkg/convert/v2 => ../../../pkg/convert
	github.com/rodrigocelsius/go-nitro/pkg/uuid/v2 => ../../../pkg/uuid
	github.com/rodrigocelsius/go-nitro/pkg/v2 => ../../../pkg
	github.com/rodrigocelsius/go-nitro/ports/v2 => ../../../ports
	github.com/rodrigocelsius/go-nitro/queue/v2 => ../../../queue
	github.com/rodrigocelsius/go-nitro/resilience/v2 => ../../../resilience
	github.com/rodrigocelsius/go-nitro/scheduler/v2 => ../../../scheduler
	github.com/rodrigocelsius/go-nitro/usecases/v2 => ../../../usecases
	github.com/rodrigocelsius/go-nitro/v2 => ../../..
	github.com/rodrigocelsius/go-nitro/webhooks/sqlstore/v2 => ../../../webhooks/sqlstore
	github.com/rodrigocelsius/go-nitro/webhooks/v2 => ../../../webhooks
)

require (
	github.com/rodrigocelsius/go-nitro/billing/sqlstore/v2 v2.4.5
	github.com/rodrigocelsius/go-nitro/billing/v2 v2.4.5
	github.com/rodrigocelsius/go-nitro/data/adapter/sql/v2 v2.4.5
	github.com/rodrigocelsius/go-nitro/identity/sqlstore/v2 v2.4.5
	github.com/rodrigocelsius/go-nitro/identity/v2 v2.4.5
	github.com/rodrigocelsius/go-nitro/pkg/v2 v2.4.5
)

require (
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/go-sql-driver/mysql v1.11.0 // indirect
	github.com/golang-jwt/jwt/v5 v5.4.0 // indirect
	github.com/golang-sql/civil v0.0.0-20220223132316-b832511892a9 // indirect
	github.com/golang-sql/sqlexp v0.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.13.0 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/microsoft/go-mssqldb v1.12.0 // indirect
	github.com/molecule-man/go-brrr v1.3.1 // indirect
	github.com/nats-io/nats.go v1.56.0 // indirect
	github.com/nats-io/nkeys v0.4.17 // indirect
	github.com/nats-io/nuid v1.0.1 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/pierrec/lz4/v4 v4.1.15 // indirect
	github.com/rabbitmq/amqp091-go v1.16.0 // indirect
	github.com/redis/go-redis/v9 v9.24.1 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/rodrigocelsius/go-nitro/adapters/amqp/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/bcrypt/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/jwt/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/keycloak/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/oauth2/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/oidc/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/auth/session/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/cache/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/fasthttp/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/kafka/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/nats/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/adapters/otel/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/blinq/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/codegen/openapi/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/data/gateway/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/domain/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/pkg/uuid/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/ports/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/queue/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/resilience/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/scheduler/v2 v2.4.5 // indirect
	github.com/rodrigocelsius/go-nitro/usecases/v2 v2.4.5 // indirect
	github.com/segmentio/kafka-go v0.4.51 // indirect
	github.com/shopspring/decimal v1.4.0 // indirect
	github.com/valyala/bytebufferpool v1.0.0 // indirect
	github.com/valyala/fasthttp v1.81.0 // indirect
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
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
	modernc.org/sqlite v1.63.0 // indirect
)
