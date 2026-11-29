-- +goose Up
ALTER TABLE static_site_versions ADD COLUMN response_headers JSONB NOT NULL DEFAULT '{}'::jsonb;

-- +goose Down
ALTER TABLE static_site_versions DROP COLUMN response_headers;
