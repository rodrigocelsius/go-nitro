-- billing: customers, prices, subscriptions, usage, charges, coupons,
-- credits, invoices, provider events, the event outbox and leases. Each
-- entity is kept whole in "data" (JSON); the columns beside it are the ones
-- queried, kept in step by the store.

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}customers (
    id          TEXT    PRIMARY KEY,
    owner_id    TEXT    NOT NULL,
    status      TEXT    NOT NULL,
    provider    TEXT    NOT NULL DEFAULT '',
    provider_id TEXT    NOT NULL DEFAULT '',
    created_at  {{.TS}} NOT NULL,
    data        TEXT    NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}customers_owner_idx ON {{.P}}customers (owner_id);
CREATE INDEX IF NOT EXISTS {{.P}}customers_provider_idx ON {{.P}}customers (provider, provider_id);
CREATE INDEX IF NOT EXISTS {{.P}}customers_created_idx ON {{.P}}customers (created_at, id);

CREATE TABLE IF NOT EXISTS {{.P}}prices (
    id         TEXT    PRIMARY KEY,
    price_key  TEXT    NOT NULL,
    currency   TEXT    NOT NULL,
    active     INTEGER NOT NULL,
    created_at {{.TS}} NOT NULL,
    data       TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}prices_key_idx ON {{.P}}prices (price_key, currency, active);

CREATE TABLE IF NOT EXISTS {{.P}}subscriptions (
    id           TEXT    PRIMARY KEY,
    customer_id  TEXT    NOT NULL,
    status       TEXT    NOT NULL,
    period_end   {{.TS}} NOT NULL,
    trial_end    {{.TS}},
    trial_notice INTEGER NOT NULL DEFAULT 0,
    live         TEXT,
    created_at   {{.TS}} NOT NULL,
    data         TEXT    NOT NULL
);
-- live is the customer id while the subscription is not canceled: one at a time.
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}subscriptions_live_idx ON {{.P}}subscriptions (live);
CREATE INDEX IF NOT EXISTS {{.P}}subscriptions_customer_idx ON {{.P}}subscriptions (customer_id, created_at);
CREATE INDEX IF NOT EXISTS {{.P}}subscriptions_due_idx ON {{.P}}subscriptions (status, period_end);

CREATE TABLE IF NOT EXISTS {{.P}}usage (
    customer_id TEXT    NOT NULL,
    idem_key    TEXT    NOT NULL,
    meter       TEXT    NOT NULL,
    milli       BIGINT  NOT NULL,
    at          {{.TS}} NOT NULL,
    PRIMARY KEY (customer_id, idem_key)
);
CREATE INDEX IF NOT EXISTS {{.P}}usage_at_idx ON {{.P}}usage (customer_id, at);

CREATE TABLE IF NOT EXISTS {{.P}}charges (
    id          TEXT    PRIMARY KEY,
    customer_id TEXT    NOT NULL,
    invoice_id  TEXT    NOT NULL DEFAULT '',
    created_at  {{.TS}} NOT NULL,
    data        TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}charges_pending_idx ON {{.P}}charges (customer_id, invoice_id);

CREATE TABLE IF NOT EXISTS {{.P}}coupons (
    id              TEXT    PRIMARY KEY,
    code            TEXT    NOT NULL,
    redemptions     INTEGER NOT NULL DEFAULT 0,
    max_redemptions INTEGER NOT NULL DEFAULT 0,
    created_at      {{.TS}} NOT NULL,
    data            TEXT    NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}coupons_code_idx ON {{.P}}coupons (code);

CREATE TABLE IF NOT EXISTS {{.P}}credits (
    id          TEXT    PRIMARY KEY,
    customer_id TEXT    NOT NULL,
    created_at  {{.TS}} NOT NULL,
    data        TEXT    NOT NULL
);
CREATE INDEX IF NOT EXISTS {{.P}}credits_customer_idx ON {{.P}}credits (customer_id, created_at);

CREATE TABLE IF NOT EXISTS {{.P}}invoices (
    id              TEXT    PRIMARY KEY,
    number          TEXT    NOT NULL,
    customer_id     TEXT    NOT NULL,
    period_key      TEXT,
    status          TEXT    NOT NULL,
    next_attempt_at {{.TS}},
    provider_ref    TEXT    NOT NULL DEFAULT '',
    created_at      {{.TS}} NOT NULL,
    data            TEXT    NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}invoices_number_idx ON {{.P}}invoices (number);
-- period_key is "<subscription>/<period start>": a period is invoiced once.
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}invoices_period_idx ON {{.P}}invoices (period_key);
CREATE INDEX IF NOT EXISTS {{.P}}invoices_customer_idx ON {{.P}}invoices (customer_id, created_at, id);
CREATE INDEX IF NOT EXISTS {{.P}}invoices_due_idx ON {{.P}}invoices (status, next_attempt_at);
CREATE INDEX IF NOT EXISTS {{.P}}invoices_ref_idx ON {{.P}}invoices (provider_ref);

CREATE TABLE IF NOT EXISTS {{.P}}invoice_seqs (
    k TEXT   PRIMARY KEY,
    n BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS {{.P}}notices (
    k TEXT PRIMARY KEY
);

CREATE TABLE IF NOT EXISTS {{.P}}provider_events (
    provider TEXT    NOT NULL,
    event_id TEXT    NOT NULL,
    at       {{.TS}} NOT NULL,
    PRIMARY KEY (provider, event_id)
);

CREATE TABLE IF NOT EXISTS {{.P}}events (
    id           TEXT    PRIMARY KEY,
    type         TEXT    NOT NULL,
    customer_id  TEXT    NOT NULL DEFAULT '',
    owner_id     TEXT    NOT NULL DEFAULT '',
    data         TEXT    NOT NULL,
    created_at   {{.TS}} NOT NULL,
    attempts     INTEGER NOT NULL DEFAULT 0,
    next_at      {{.TS}} NOT NULL,
    delivered_at {{.TS}},
    last_error   TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS {{.P}}events_due_idx ON {{.P}}events (delivered_at, next_at);

CREATE TABLE IF NOT EXISTS {{.P}}locks (
    name        TEXT    PRIMARY KEY,
    owner       TEXT    NOT NULL,
    lease_until {{.TS}} NOT NULL
);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}locks;
DROP TABLE IF EXISTS {{.P}}events;
DROP TABLE IF EXISTS {{.P}}provider_events;
DROP TABLE IF EXISTS {{.P}}notices;
DROP TABLE IF EXISTS {{.P}}invoice_seqs;
DROP TABLE IF EXISTS {{.P}}invoices;
DROP TABLE IF EXISTS {{.P}}credits;
DROP TABLE IF EXISTS {{.P}}coupons;
DROP TABLE IF EXISTS {{.P}}charges;
DROP TABLE IF EXISTS {{.P}}usage;
DROP TABLE IF EXISTS {{.P}}subscriptions;
DROP TABLE IF EXISTS {{.P}}prices;
DROP TABLE IF EXISTS {{.P}}customers;
