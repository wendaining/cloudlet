-- +goose Up
ALTER TABLE worker_deployments ADD COLUMN manifest_digest TEXT NOT NULL DEFAULT ''
    CHECK (manifest_digest = '' OR manifest_digest ~ '^[0-9a-f]{64}$');

-- +goose Down
ALTER TABLE worker_deployments DROP COLUMN manifest_digest;
