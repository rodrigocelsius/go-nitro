-- identity/scim: provisioning configurations and the directories (users
-- and groups) identity providers keep through SCIM 2.0.

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}scim_configs (
    org_id       TEXT    PRIMARY KEY,
    default_role TEXT    NOT NULL,
    group_roles  TEXT    NOT NULL DEFAULT '{}',
    token_hash   TEXT    NOT NULL DEFAULT '',
    token_hint   TEXT    NOT NULL DEFAULT '',
    created_at   {{.TS}} NOT NULL,
    updated_at   {{.TS}} NOT NULL,
    last_used_at {{.TS}}
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}scim_configs_token_key ON {{.P}}scim_configs (token_hash) WHERE token_hash <> '';

CREATE TABLE IF NOT EXISTS {{.P}}scim_resources (
    id          {{.UUID}} PRIMARY KEY,
    org_id      TEXT      NOT NULL,
    kind        TEXT      NOT NULL,
    external_id TEXT      NOT NULL DEFAULT '',
    name        TEXT      NOT NULL,
    name_key    TEXT      NOT NULL,
    data        TEXT      NOT NULL DEFAULT '{}',
    created_at  {{.TS}}   NOT NULL,
    updated_at  {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}scim_resources_name_key ON {{.P}}scim_resources (org_id, kind, name_key);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}scim_resources;
DROP TABLE IF EXISTS {{.P}}scim_configs;
