-- identity: revoke the sessions of a tenant (Identity.EndTenantSessions).

-- +goose Up

CREATE INDEX IF NOT EXISTS {{.P}}sessions_tenant_idx ON {{.P}}sessions (tenant_id) WHERE revoked_at IS NULL;

-- +goose Down

DROP INDEX IF EXISTS {{.P}}sessions_tenant_idx;
