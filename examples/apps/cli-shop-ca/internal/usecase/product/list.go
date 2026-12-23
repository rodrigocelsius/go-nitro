package product

import (
	"context"

	"github.com/rodrigocelsius/go-nitro/examples/apps/cli-shop-ca/v3/internal/model"
)

func List(ctx context.Context, repo Repository, f Filter) ([]model.Product, error) {
	return repo.FindAll(ctx, f)
}
