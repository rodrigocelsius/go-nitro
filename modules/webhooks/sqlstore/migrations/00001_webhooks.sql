-- webhooks: endpoints, messages (outbox), deliveries (leased), attempts and
-- remembered inbound ids.

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}endpoints (
    id              {{.UUID}} PRIMARY KEY,
    tenant_id       TEXT      NOT NULL DEFAULT '',
    url             TEXT      NOT NULL,
    description     TEXT      NOT NULL DEFAULT '',
    event_types     TEXT      NOT NULL DEFAULT '',
    secret          TEXT      NOT NULL,
    prev_secret     TEXT      NOT NULL DEFAULT '',
    prev_until      {{.TS}},
    status          TEXT      NOT NULL,
    disabled_reason TEXT      NOT NULL DEFAULT '',
    failing_since   {{.TS}},
    created_at      {{.TS}}   NOT NULL,
    updated_at      {{.TS}}   NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}endpoints_tenant_idx ON {{.P}}endpoints (tenant_id, created_at);

CREATE TABLE IF NOT EXISTS {{.P}}messages (
    id              TEXT    PRIMARY KEY,
    tenant_id       TEXT    NOT NULL DEFAULT '',
    event_type      TEXT    NOT NULL,
    payload         TEXT    NOT NULL,
    idempotency_key TEXT,
    created_at      {{.TS}} NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}messages_key_idx ON {{.P}}messages (tenant_id, idempotency_key);
CREATE INDEX IF NOT EXISTS {{.P}}messages_tenant_idx ON {{.P}}messages (tenant_id, created_at, id);
CREATE INDEX IF NOT EXISTS {{.P}}messages_created_idx ON {{.P}}messages (created_at);

CREATE TABLE IF NOT EXISTS {{.P}}deliveries (
    id          {{.UUID}} PRIMARY KEY,
    message_id  TEXT      NOT NULL REFERENCES {{.P}}messages (id) ON DELETE CASCADE,
    endpoint_id {{.UUID}} NOT NULL REFERENCES {{.P}}endpoints (id) ON DELETE CASCADE,
    tenant_id   TEXT      NOT NULL DEFAULT '',
    status      TEXT      NOT NULL,
    attempts    INTEGER   NOT NULL DEFAULT 0,
    next_at     {{.TS}}   NOT NULL,
    lease_owner TEXT      NOT NULL DEFAULT '',
    lease_until {{.TS}},
    last_status INTEGER   NOT NULL DEFAULT 0,
    created_at  {{.TS}}   NOT NULL,
    updated_at  {{.TS}}   NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}deliveries_due_idx ON {{.P}}deliveries (status, next_at);
CREATE INDEX IF NOT EXISTS {{.P}}deliveries_message_idx ON {{.P}}deliveries (message_id);
CREATE INDEX IF NOT EXISTS {{.P}}deliveries_endpoint_idx ON {{.P}}deliveries (endpoint_id);

CREATE TABLE IF NOT EXISTS {{.P}}attempts (
    id          {{.UUID}} PRIMARY KEY,
    delivery_id {{.UUID}} NOT NULL REFERENCES {{.P}}deliveries (id) ON DELETE CASCADE,
    message_id  TEXT      NOT NULL,
    endpoint_id {{.UUID}} NOT NULL,
    at          {{.TS}}   NOT NULL,
    status_code INTEGER   NOT NULL DEFAULT 0,
    latency_ms  BIGINT    NOT NULL DEFAULT 0,
    response    TEXT      NOT NULL DEFAULT '',
    error       TEXT      NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS {{.P}}attempts_message_idx ON {{.P}}attempts (message_id, at);

CREATE TABLE IF NOT EXISTS {{.P}}seen (
    key        TEXT    PRIMARY KEY,
    expires_at {{.TS}} NOT NULL
);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}seen;
DROP TABLE IF EXISTS {{.P}}attempts;
DROP TABLE IF EXISTS {{.P}}deliveries;
DROP TABLE IF EXISTS {{.P}}messages;
DROP TABLE IF EXISTS {{.P}}endpoints;
