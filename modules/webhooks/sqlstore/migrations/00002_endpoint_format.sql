-- webhooks: the shape of an endpoint's deliveries (webhooks.WithFormat).

-- +goose Up
ALTER TABLE {{.P}}endpoints ADD COLUMN format TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE {{.P}}endpoints DROP COLUMN format;
