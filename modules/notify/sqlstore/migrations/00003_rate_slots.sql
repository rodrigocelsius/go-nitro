-- notify: send slots per recipient and channel (NOTIFY_RATE_LIMIT). A slot
-- is held until a window after its send; taking one is a conditional
-- update or an insert on the primary key, so replicas never exceed the limit.

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}rate_slots (
    id           TEXT    PRIMARY KEY,
    tenant_id    TEXT    NOT NULL DEFAULT '',
    recipient_id TEXT    NOT NULL,
    channel      TEXT    NOT NULL,
    slot         INTEGER NOT NULL,
    delivery_id  TEXT    NOT NULL,
    held_until   {{.TS}} NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}rate_slots_key_idx ON {{.P}}rate_slots (tenant_id, recipient_id, channel);
CREATE INDEX IF NOT EXISTS {{.P}}rate_slots_delivery_idx ON {{.P}}rate_slots (delivery_id);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}rate_slots;
