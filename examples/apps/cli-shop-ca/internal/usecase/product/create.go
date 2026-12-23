package product

import (
	"context"

	"github.com/rodrigocelsius/go-nitro/examples/apps/cli-shop-ca/v3/internal/model"
)

func Create(ctx context.Context, repo Repository, in *model.Product) (*model.Product, error) {
	return repo.Create(ctx, in)
}
