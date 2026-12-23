// Package repository adapts BLinq Stores to the usecase Repository ports.
package repository

import (
	pgxadapter "github.com/rodrigocelsius/go-nitro/data/adapter/pgx/v3"
	sqladapter "github.com/rodrigocelsius/go-nitro/data/adapter/sql/v3"

	"github.com/rodrigocelsius/go-nitro/examples/resource/order-business/v3/internal/model"
	"github.com/rodrigocelsius/go-nitro/examples/resource/order-business/v3/internal/usecase/order"
)

// NewOrderRepository adapts a BLinq Store to order.Repository
// (FindByID/List/Create/Update/Delete over the full struct).
func NewOrderRepository(store *sqladapter.Store[model.Order]) order.Repository {
	return pgxadapter.NewStoreRepo[model.Order](store)
}
