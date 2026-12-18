//go:build !nitro_noamqp

package nitro

import (
	"os"

	"github.com/rodrigocelsius/go-nitro/adapters/amqp/v2"
)

// RabbitMQ broker. Exclude with -tags nitro_noamqp.

// RabbitConfig configures the RabbitMQ adapter.
type RabbitConfig = amqp.Config

// RabbitQueue is the RabbitMQ client (implements Queue).
type RabbitQueue = amqp.Client

// NewRabbitQueue dials RabbitMQ (topic exchange).
func NewRabbitQueue(cfg RabbitConfig) (*RabbitQueue, error) {
	return amqp.Open(cfg)
}

// NewRabbitQueueFromEnv reads RABBITMQ_URL / RABBITMQ_EXCHANGE / RABBITMQ_PREFETCH.
func NewRabbitQueueFromEnv() (*RabbitQueue, error) {
	cfg := amqp.DefaultConfig()
	if v := os.Getenv("RABBITMQ_URL"); v != "" {
		cfg.URL = v
	}
	if v := os.Getenv("RABBITMQ_EXCHANGE"); v != "" {
		cfg.Exchange = v
	}
	if v := os.Getenv("RABBITMQ_PREFETCH"); v != "" {
		var n int
		for _, c := range v {
			if c < '0' || c > '9' {
				n = 0
				break
			}
			n = n*10 + int(c-'0')
		}
		if n > 0 {
			cfg.Prefetch = n
		}
	}
	return amqp.Open(cfg)
}

// DefaultRabbitConfig returns adapter defaults.
func DefaultRabbitConfig() RabbitConfig {
	return amqp.DefaultConfig()
}

func init() {
	registerBroker("rabbitmq", "RABBITMQ_URL", func() (Queue, error) { return NewRabbitQueueFromEnv() })
}
