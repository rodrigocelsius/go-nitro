-- identity/sso: organizations' identity providers, their e-mail domains
-- (one organization holds a domain verified) and used assertion ids.

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}sso_connections (
    org_id          TEXT    PRIMARY KEY,
    idp_entity_id   TEXT    NOT NULL,
    idp_sso_url     TEXT    NOT NULL,
    idp_certificate TEXT    NOT NULL,
    default_role    TEXT    NOT NULL,
    enforce         BOOLEAN NOT NULL DEFAULT FALSE,
    created_at      {{.TS}} NOT NULL,
    updated_at      {{.TS}} NOT NULL
);

CREATE TABLE IF NOT EXISTS {{.P}}sso_domains (
    org_id      TEXT    NOT NULL,
    name        TEXT    NOT NULL,
    token       TEXT    NOT NULL,
    position    INTEGER NOT NULL DEFAULT 0,
    verified_at {{.TS}},
    PRIMARY KEY (org_id, name)
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}sso_domains_verified_key ON {{.P}}sso_domains (name) WHERE verified_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS {{.P}}sso_assertions (
    id         TEXT    PRIMARY KEY,
    expires_at {{.TS}} NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}sso_assertions_expires_idx ON {{.P}}sso_assertions (expires_at);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}sso_assertions;
DROP TABLE IF EXISTS {{.P}}sso_domains;
DROP TABLE IF EXISTS {{.P}}sso_connections;
