package handler

import (
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"
	nitro "github.com/rodrigocelsius/go-nitro/v3"

	"github.com/rodrigocelsius/go-nitro/examples/apps/cleanarch-blinq/v3/internal/model"
)

// Register mounts health + Resource CRUD for Product (Convention over Configuration).
func Register(app *nitro.App, store *sqladapter.Store[model.Product]) {
	app.Get("/health", Health)
	app.Resource(&model.Product{}, store, &nitro.ResourceConfig{
		NoCache:    true,
		Filterable: []string{"name", "price", "active"},
		Sortable:   []string{"name", "price", "active", "id", "created_at", "updated_at"},
		FilterRules: []nitro.FilterRule{
			{Param: "q", Field: "name", Op: "icontains"},
		},
	})
}
