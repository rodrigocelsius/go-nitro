package main

import (
	"context"
	"fmt"
	"log"

	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v2"
	nitro "github.com/rodrigocelsius/go-nitro/pkg/v2"

	"github.com/rodrigocelsius/go-nitro/examples/v1/saas/v2/internal/config"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	ctx := context.Background()
	db, err := sqladapter.OpenEnv(ctx)
	if err != nil {
		log.Fatalf("db: %v (set DATABASE_URL / DB_DSN and NITRO_DB_DRIVER)", err)
	}
	defer db.Close()
	if err := db.MigrateUp(ctx); err != nil {
		log.Fatalf("migrate: %v", err)
	}

	s := build(cfg, db)
	rdb, err := nitro.ValkeyClientFromEnv()
	if err != nil {
		log.Fatalf("cache: %v", err)
	}
	if rdb != nil {
		s.app.SetCache(nitro.RedisCache(rdb))
	}

	nitro.Ok(s.app.Listen(fmt.Sprintf(":%d", cfg.Port)))
}
