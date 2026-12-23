package product

import (
	"context"

	"github.com/rodrigocelsius/go-nitro/examples/apps/cleanarch/v3/internal/model"
)

func List(ctx context.Context, repo Repository) ([]model.Product, error) {
	return repo.FindAll(ctx)
}
