-- +goose Up
CREATE TABLE worker_deployment_secrets (
    deployment_id UUID NOT NULL REFERENCES worker_deployments(id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK (name ~ '^[A-Za-z_][A-Za-z0-9_]{0,127}$'),
    secret_version_id UUID NOT NULL REFERENCES project_secret_versions(id) ON DELETE RESTRICT,
    PRIMARY KEY (deployment_id, name)
);

CREATE INDEX worker_deployment_secrets_version_idx ON worker_deployment_secrets (secret_version_id);

-- +goose Down
DROP TABLE worker_deployment_secrets;
