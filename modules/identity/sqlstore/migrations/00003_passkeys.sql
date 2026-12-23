-- identity: passkeys (WebAuthn credentials) and single-use ceremonies (F6.4).

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}passkeys (
    id            {{.UUID}} PRIMARY KEY,
    account_id    {{.UUID}} NOT NULL REFERENCES {{.P}}accounts (id) ON DELETE CASCADE,
    credential_id TEXT      NOT NULL,
    name          TEXT      NOT NULL DEFAULT '',
    credential    TEXT      NOT NULL,
    synced        BOOLEAN   NOT NULL DEFAULT FALSE,
    created_at    {{.TS}}   NOT NULL,
    last_used_at  {{.TS}}
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}passkeys_credential_key ON {{.P}}passkeys (credential_id);
CREATE INDEX IF NOT EXISTS {{.P}}passkeys_account_idx ON {{.P}}passkeys (account_id);

-- account_id is empty for a sign-in ceremony, which starts anonymous.
CREATE TABLE IF NOT EXISTS {{.P}}challenges (
    id             {{.UUID}} PRIMARY KEY,
    purpose        TEXT      NOT NULL,
    challenge_hash TEXT      NOT NULL,
    account_id     TEXT      NOT NULL DEFAULT '',
    session_id     TEXT      NOT NULL DEFAULT '',
    state          TEXT      NOT NULL,
    expires_at     {{.TS}}   NOT NULL,
    created_at     {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}challenges_hash_key ON {{.P}}challenges (challenge_hash);
CREATE INDEX IF NOT EXISTS {{.P}}challenges_expires_idx ON {{.P}}challenges (expires_at);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}challenges;
DROP TABLE IF EXISTS {{.P}}passkeys;
