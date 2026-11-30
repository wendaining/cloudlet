-- +goose Up
ALTER TABLE project_routes ADD COLUMN static_site_primary BOOLEAN NOT NULL DEFAULT FALSE;
UPDATE project_routes SET static_site_primary = TRUE WHERE static_site_version_id IS NOT NULL;
ALTER TABLE project_routes ADD CONSTRAINT project_routes_primary_static_site
    CHECK (NOT static_site_primary OR static_site_version_id IS NOT NULL);
DROP INDEX project_routes_active_site_idx;
CREATE UNIQUE INDEX project_routes_primary_site_idx ON project_routes (project_id, resource) WHERE static_site_primary;
CREATE INDEX project_routes_site_domains_idx ON project_routes (project_id, resource, host) WHERE static_site_version_id IS NOT NULL;

-- +goose Down
DROP INDEX project_routes_site_domains_idx;
DROP INDEX project_routes_primary_site_idx;
WITH removed AS (
    DELETE FROM project_routes WHERE static_site_version_id IS NOT NULL AND NOT static_site_primary RETURNING id
)
UPDATE route_snapshot SET version = version + 1 WHERE id = 1 AND EXISTS (SELECT 1 FROM removed);
CREATE UNIQUE INDEX project_routes_active_site_idx ON project_routes (resource) WHERE static_site_version_id IS NOT NULL;
ALTER TABLE project_routes DROP COLUMN static_site_primary;
