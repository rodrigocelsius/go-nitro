-- identity: sessions delegated to OAuth clients (client and scopes).

-- +goose Up

ALTER TABLE {{.P}}sessions ADD COLUMN client_id TEXT NOT NULL DEFAULT '';
ALTER TABLE {{.P}}sessions ADD COLUMN scopes TEXT NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE {{.P}}sessions DROP COLUMN scopes;
ALTER TABLE {{.P}}sessions DROP COLUMN client_id;
