-- identity/oauthserver: OAuth clients, authorization codes and device
-- authorizations. Grants are rows of sessions (client_id, scopes).

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}oauth_clients (
    id            TEXT    PRIMARY KEY,
    name          TEXT    NOT NULL,
    redirect_uris TEXT    NOT NULL DEFAULT '',
    created_at    {{.TS}} NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}oauth_clients_created_idx ON {{.P}}oauth_clients (created_at);

CREATE TABLE IF NOT EXISTS {{.P}}oauth_codes (
    id           {{.UUID}} PRIMARY KEY,
    code_hash    TEXT      NOT NULL,
    client_id    TEXT      NOT NULL,
    account_id   TEXT      NOT NULL,
    tenant_id    TEXT      NOT NULL DEFAULT '',
    scopes       TEXT      NOT NULL DEFAULT '',
    amr          TEXT      NOT NULL DEFAULT '',
    redirect_uri TEXT      NOT NULL,
    challenge    TEXT      NOT NULL,
    expires_at   {{.TS}}   NOT NULL,
    created_at   {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}oauth_codes_hash_key ON {{.P}}oauth_codes (code_hash);

CREATE TABLE IF NOT EXISTS {{.P}}oauth_devices (
    id           {{.UUID}} PRIMARY KEY,
    code_hash    TEXT      NOT NULL,
    user_code    TEXT      NOT NULL,
    client_id    TEXT      NOT NULL,
    device_name  TEXT      NOT NULL DEFAULT '',
    scopes       TEXT      NOT NULL DEFAULT '',
    tenant_id    TEXT      NOT NULL DEFAULT '',
    account_id   TEXT      NOT NULL DEFAULT '',
    amr          TEXT      NOT NULL DEFAULT '',
    status       TEXT      NOT NULL,
    expires_at   {{.TS}}   NOT NULL,
    last_poll_at {{.TS}},
    created_at   {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}oauth_devices_hash_key ON {{.P}}oauth_devices (code_hash);
CREATE INDEX IF NOT EXISTS {{.P}}oauth_devices_user_code_idx ON {{.P}}oauth_devices (user_code, status);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}oauth_devices;
DROP TABLE IF EXISTS {{.P}}oauth_codes;
DROP TABLE IF EXISTS {{.P}}oauth_clients;
