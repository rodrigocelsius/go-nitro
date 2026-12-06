-- identity: accounts linked to OAuth2/OIDC providers (F6.3).

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}identities (
    id         {{.UUID}} PRIMARY KEY,
    account_id {{.UUID}} NOT NULL REFERENCES {{.P}}accounts (id) ON DELETE CASCADE,
    provider   TEXT      NOT NULL,
    subject    TEXT      NOT NULL,
    email      TEXT      NOT NULL DEFAULT '',
    created_at {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}identities_subject_key ON {{.P}}identities (provider, subject);
CREATE INDEX IF NOT EXISTS {{.P}}identities_account_idx ON {{.P}}identities (account_id);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}identities;
