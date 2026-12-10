-- identity/audit: who changed what, per organization and platform-wide.

-- +goose Up

CREATE TABLE IF NOT EXISTS {{.P}}audit_log (
    id          {{.UUID}} PRIMARY KEY,
    at          {{.TS}}   NOT NULL,
    service     TEXT      NOT NULL DEFAULT '',
    actor_type  TEXT      NOT NULL DEFAULT '',
    actor_id    TEXT      NOT NULL DEFAULT '',
    actor_email TEXT      NOT NULL DEFAULT '',
    client_id   TEXT      NOT NULL DEFAULT '',
    org_id      TEXT      NOT NULL DEFAULT '',
    action      TEXT      NOT NULL,
    targets     TEXT      NOT NULL DEFAULT '',
    status      INTEGER   NOT NULL DEFAULT 0,
    ip          TEXT      NOT NULL DEFAULT '',
    user_agent  TEXT      NOT NULL DEFAULT '',
    request_id  TEXT      NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS {{.P}}audit_log_at_idx ON {{.P}}audit_log (at);
CREATE INDEX IF NOT EXISTS {{.P}}audit_log_org_idx ON {{.P}}audit_log (org_id, at);
CREATE INDEX IF NOT EXISTS {{.P}}audit_log_actor_idx ON {{.P}}audit_log (actor_id, at);

-- +goose Down

DROP TABLE IF EXISTS {{.P}}audit_log;
