package config

import (
	"github.com/rodrigocelsius/go-nitro/modules/billing/v3"
	"github.com/rodrigocelsius/go-nitro/modules/identity/v3"
	"github.com/rodrigocelsius/go-nitro/modules/notify/v3"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"
)

type Config struct {
	Port        int    `env:"PORT" default:"8080"`
	Env         string `env:"NITRO_ENV" default:"production"`
	ServiceName string `env:"SERVICE_NAME" default:"app"`
	DB          DBConfig
	Identity    identity.Config // IDENTITY_*, SMTP_URL
	Notify      notify.Config   // NOTIFY_*, SMTP_URL
	Webhooks    webhooks.Config // WEBHOOKS_*
	Billing     billing.Config  // BILLING_*
}

func Load() (Config, error) {
	// Export .env / .env.local to the process (real env vars win) so code that
	// reads os.Getenv — sqladapter.OpenEnv, OTEL, REDIS_ADDR — sees the same
	// values as Config. No-op when the files are absent (containers).
	nitro.LoadDotEnv()
	return nitro.ConfigOf[Config]()
}

type DBConfig struct {
	DSN string `env:"DB_DSN,DATABASE_URL"`
}
