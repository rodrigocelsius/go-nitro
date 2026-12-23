-- notify: push devices (FCM tokens, Web Push subscriptions), sealed.

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}devices (
    id           {{.UUID}} PRIMARY KEY,
    tenant_id    TEXT      NOT NULL DEFAULT '',
    recipient_id TEXT      NOT NULL,
    kind         TEXT      NOT NULL,
    token        TEXT      NOT NULL DEFAULT '',
    token_hash   TEXT      NOT NULL,
    created_at   {{.TS}}   NOT NULL,
    last_seen_at {{.TS}}   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}devices_token_idx ON {{.P}}devices (tenant_id, recipient_id, kind, token_hash);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}devices;
