-- identity: organizations, invitations and API keys (F6.5). Members are
-- role assignments whose tenant_id is the organization id.

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}orgs (
    id         {{.UUID}} PRIMARY KEY,
    name       TEXT      NOT NULL,
    created_by TEXT      NOT NULL DEFAULT '',
    created_at {{.TS}}   NOT NULL,
    updated_at {{.TS}}   NOT NULL
);

CREATE TABLE IF NOT EXISTS {{.P}}invitations (
    id          {{.UUID}} PRIMARY KEY,
    org_id      {{.UUID}} NOT NULL REFERENCES {{.P}}orgs (id) ON DELETE CASCADE,
    email       TEXT      NOT NULL,
    role        TEXT      NOT NULL,
    token_hash  TEXT      NOT NULL,
    invited_by  TEXT      NOT NULL DEFAULT '',
    expires_at  {{.TS}}   NOT NULL,
    accepted_at {{.TS}},
    created_at  {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}invitations_hash_key ON {{.P}}invitations (token_hash);
CREATE INDEX IF NOT EXISTS {{.P}}invitations_org_idx ON {{.P}}invitations (org_id, email);

CREATE TABLE IF NOT EXISTS {{.P}}api_keys (
    id           {{.UUID}} PRIMARY KEY,
    org_id       {{.UUID}} NOT NULL REFERENCES {{.P}}orgs (id) ON DELETE CASCADE,
    name         TEXT      NOT NULL,
    key_hash     TEXT      NOT NULL,
    hint         TEXT      NOT NULL DEFAULT '',
    permissions  TEXT      NOT NULL DEFAULT '',
    created_by   TEXT      NOT NULL DEFAULT '',
    expires_at   {{.TS}},
    revoked_at   {{.TS}},
    last_used_at {{.TS}},
    created_at   {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}api_keys_hash_key ON {{.P}}api_keys (key_hash);
CREATE INDEX IF NOT EXISTS {{.P}}api_keys_org_idx ON {{.P}}api_keys (org_id);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}api_keys;
DROP TABLE IF EXISTS {{.P}}invitations;
DROP TABLE IF EXISTS {{.P}}orgs;
