-- identity: organization slugs and deletion with a restore window. The
-- columns are removed_*: BLinq hides rows whose deleted_at is set.

-- +goose Up

ALTER TABLE {{.P}}orgs ADD COLUMN slug TEXT NOT NULL DEFAULT '';
ALTER TABLE {{.P}}orgs ADD COLUMN removed_at {{.TS}};
ALTER TABLE {{.P}}orgs ADD COLUMN removed_by TEXT NOT NULL DEFAULT '';
ALTER TABLE {{.P}}orgs ADD COLUMN removed_roles TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS {{.P}}orgs_slug_key ON {{.P}}orgs (slug) WHERE slug <> '';
CREATE INDEX IF NOT EXISTS {{.P}}orgs_removed_idx ON {{.P}}orgs (removed_at) WHERE removed_at IS NOT NULL;

-- +goose Down

DROP INDEX IF EXISTS {{.P}}orgs_removed_idx;
DROP INDEX IF EXISTS {{.P}}orgs_slug_key;
ALTER TABLE {{.P}}orgs DROP COLUMN removed_roles;
ALTER TABLE {{.P}}orgs DROP COLUMN removed_by;
ALTER TABLE {{.P}}orgs DROP COLUMN removed_at;
ALTER TABLE {{.P}}orgs DROP COLUMN slug;
