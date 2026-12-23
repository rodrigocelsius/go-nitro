-- notify: notifications (outbox), deliveries (leased), the in-app feed,
-- preferences and chat targets.

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}notifications (
    id              TEXT    PRIMARY KEY,
    tenant_id       TEXT    NOT NULL DEFAULT '',
    type            TEXT    NOT NULL,
    recipient_id    TEXT    NOT NULL DEFAULT '',
    recipient       TEXT    NOT NULL DEFAULT '{}',
    data            TEXT    NOT NULL DEFAULT 'null',
    locale          TEXT    NOT NULL DEFAULT '',
    idempotency_key TEXT,
    send_at         {{.TS}} NOT NULL,
    created_at      {{.TS}} NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}notifications_key_idx ON {{.P}}notifications (tenant_id, recipient_id, type, idempotency_key);
CREATE INDEX IF NOT EXISTS {{.P}}notifications_created_idx ON {{.P}}notifications (created_at, id);

CREATE TABLE IF NOT EXISTS {{.P}}deliveries (
    id              {{.UUID}} PRIMARY KEY,
    notification_id TEXT      NOT NULL REFERENCES {{.P}}notifications (id) ON DELETE CASCADE,
    tenant_id       TEXT      NOT NULL DEFAULT '',
    recipient_id    TEXT      NOT NULL DEFAULT '',
    type            TEXT      NOT NULL,
    channel         TEXT      NOT NULL,
    status          TEXT      NOT NULL,
    attempts        INTEGER   NOT NULL DEFAULT 0,
    next_at         {{.TS}}   NOT NULL,
    lease_owner     TEXT      NOT NULL DEFAULT '',
    lease_until     {{.TS}},
    digest_key      TEXT      NOT NULL DEFAULT '',
    folded_into     TEXT      NOT NULL DEFAULT '',
    error           TEXT      NOT NULL DEFAULT '',
    sent_at         {{.TS}},
    created_at      {{.TS}}   NOT NULL,
    updated_at      {{.TS}}   NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}deliveries_due_idx ON {{.P}}deliveries (status, next_at);
CREATE INDEX IF NOT EXISTS {{.P}}deliveries_notification_idx ON {{.P}}deliveries (notification_id);
CREATE INDEX IF NOT EXISTS {{.P}}deliveries_tenant_idx ON {{.P}}deliveries (tenant_id, created_at, id);
CREATE INDEX IF NOT EXISTS {{.P}}deliveries_digest_idx ON {{.P}}deliveries (digest_key, channel, status);
CREATE INDEX IF NOT EXISTS {{.P}}deliveries_sent_idx ON {{.P}}deliveries (tenant_id, recipient_id, channel, status, sent_at);

CREATE TABLE IF NOT EXISTS {{.P}}feed (
    id              {{.UUID}} PRIMARY KEY,
    tenant_id       TEXT      NOT NULL DEFAULT '',
    recipient_id    TEXT      NOT NULL,
    notification_id TEXT      NOT NULL,
    type            TEXT      NOT NULL,
    title           TEXT      NOT NULL DEFAULT '',
    body            TEXT      NOT NULL DEFAULT '',
    url             TEXT      NOT NULL DEFAULT '',
    data            TEXT      NOT NULL DEFAULT '',
    read_at         {{.TS}},
    archived_at     {{.TS}},
    created_at      {{.TS}}   NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}feed_recipient_idx ON {{.P}}feed (tenant_id, recipient_id, created_at, id);
CREATE INDEX IF NOT EXISTS {{.P}}feed_created_idx ON {{.P}}feed (created_at);

CREATE TABLE IF NOT EXISTS {{.P}}preferences (
    tenant_id    TEXT    NOT NULL DEFAULT '',
    recipient_id TEXT    NOT NULL,
    category     TEXT    NOT NULL,
    channel      TEXT    NOT NULL,
    enabled      INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, recipient_id, category, channel)
);

CREATE TABLE IF NOT EXISTS {{.P}}chat_targets (
    id          {{.UUID}} PRIMARY KEY,
    tenant_id   TEXT      NOT NULL DEFAULT '',
    kind        TEXT      NOT NULL,
    url         TEXT      NOT NULL,
    description TEXT      NOT NULL DEFAULT '',
    categories  TEXT      NOT NULL DEFAULT '',
    created_at  {{.TS}}   NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}chat_targets_tenant_idx ON {{.P}}chat_targets (tenant_id, created_at);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}chat_targets;
DROP TABLE IF EXISTS {{.P}}preferences;
DROP TABLE IF EXISTS {{.P}}feed;
DROP TABLE IF EXISTS {{.P}}deliveries;
DROP TABLE IF EXISTS {{.P}}notifications;
