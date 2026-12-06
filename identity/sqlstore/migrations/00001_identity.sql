-- identity: accounts, one-time tokens, sessions, role assignments, audit.
-- Template: {{.P}} is the table prefix (default auth_), {{.UUID}} and {{.TS}}
-- the id and timestamp types of the dialect.

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}accounts (
    id                {{.UUID}} PRIMARY KEY,
    email             TEXT      NOT NULL,
    name              TEXT      NOT NULL DEFAULT '',
    password_hash     TEXT      NOT NULL DEFAULT '',
    email_verified_at {{.TS}},
    status            TEXT      NOT NULL DEFAULT 'active',
    sessions_since    {{.TS}},
    authz_version     BIGINT    NOT NULL DEFAULT 0,
    tenant_id         TEXT      NOT NULL DEFAULT '',
    mfa_secret        TEXT      NOT NULL DEFAULT '',
    mfa_enabled_at    {{.TS}},
    mfa_last_step     BIGINT    NOT NULL DEFAULT 0,
    last_sign_in_at   {{.TS}},
    created_at        {{.TS}}   NOT NULL,
    updated_at        {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}accounts_email_key ON {{.P}}accounts (email);

CREATE TABLE IF NOT EXISTS {{.P}}tokens (
    id         {{.UUID}} PRIMARY KEY,
    account_id {{.UUID}} NOT NULL REFERENCES {{.P}}accounts (id) ON DELETE CASCADE,
    purpose    TEXT      NOT NULL,
    token_hash TEXT      NOT NULL,
    payload    TEXT      NOT NULL DEFAULT '',
    expires_at {{.TS}}   NOT NULL,
    used_at    {{.TS}},
    created_at {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}tokens_hash_key ON {{.P}}tokens (token_hash);
CREATE INDEX IF NOT EXISTS {{.P}}tokens_account_idx ON {{.P}}tokens (account_id, purpose);

CREATE TABLE IF NOT EXISTS {{.P}}sessions (
    id               {{.UUID}} PRIMARY KEY,
    account_id       {{.UUID}} NOT NULL REFERENCES {{.P}}accounts (id) ON DELETE CASCADE,
    kind             TEXT      NOT NULL,
    secret_hash      TEXT      NOT NULL DEFAULT '',
    prev_secret_hash TEXT      NOT NULL DEFAULT '',
    rotated_at       {{.TS}},
    amr              TEXT      NOT NULL DEFAULT '',
    tenant_id        TEXT      NOT NULL DEFAULT '',
    sudo_until       {{.TS}},
    user_agent       TEXT      NOT NULL DEFAULT '',
    ip               TEXT      NOT NULL DEFAULT '',
    remember         BOOLEAN   NOT NULL DEFAULT FALSE,
    created_at       {{.TS}}   NOT NULL,
    last_used_at     {{.TS}}   NOT NULL,
    idle_expires_at  {{.TS}}   NOT NULL,
    abs_expires_at   {{.TS}}   NOT NULL,
    revoked_at       {{.TS}},
    revoke_reason    TEXT      NOT NULL DEFAULT '',
    version          BIGINT    NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS {{.P}}sessions_account_idx ON {{.P}}sessions (account_id);

CREATE TABLE IF NOT EXISTS {{.P}}role_assignments (
    id         {{.UUID}} PRIMARY KEY,
    account_id {{.UUID}} NOT NULL REFERENCES {{.P}}accounts (id) ON DELETE CASCADE,
    role       TEXT      NOT NULL,
    tenant_id  TEXT      NOT NULL DEFAULT '',
    created_at {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}role_assignments_key ON {{.P}}role_assignments (account_id, role, tenant_id);

CREATE TABLE IF NOT EXISTS {{.P}}recovery_codes (
    id         {{.UUID}} PRIMARY KEY,
    account_id {{.UUID}} NOT NULL REFERENCES {{.P}}accounts (id) ON DELETE CASCADE,
    code_hash  TEXT      NOT NULL,
    used_at    {{.TS}},
    created_at {{.TS}}   NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}recovery_codes_account_idx ON {{.P}}recovery_codes (account_id);

CREATE TABLE IF NOT EXISTS {{.P}}audit (
    id         {{.UUID}} PRIMARY KEY,
    account_id {{.UUID}} NOT NULL REFERENCES {{.P}}accounts (id) ON DELETE CASCADE,
    type       TEXT      NOT NULL,
    session_id TEXT      NOT NULL DEFAULT '',
    email      TEXT      NOT NULL DEFAULT '',
    ip         TEXT      NOT NULL DEFAULT '',
    user_agent TEXT      NOT NULL DEFAULT '',
    reason     TEXT      NOT NULL DEFAULT '',
    tenant_id  TEXT      NOT NULL DEFAULT '',
    created_at {{.TS}}   NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}audit_account_idx ON {{.P}}audit (account_id, created_at);
CREATE INDEX IF NOT EXISTS {{.P}}audit_created_idx ON {{.P}}audit (created_at);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}audit;
DROP TABLE IF EXISTS {{.P}}recovery_codes;
DROP TABLE IF EXISTS {{.P}}role_assignments;
DROP TABLE IF EXISTS {{.P}}sessions;
DROP TABLE IF EXISTS {{.P}}tokens;
DROP TABLE IF EXISTS {{.P}}accounts;
