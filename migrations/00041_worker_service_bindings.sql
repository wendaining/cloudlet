-- +goose Up
ALTER TABLE worker_deployments ADD CONSTRAINT worker_deployments_project_id_id_key UNIQUE (project_id, id);

CREATE TABLE worker_deployment_service_bindings (
    project_id UUID NOT NULL,
    deployment_id UUID NOT NULL,
    name TEXT NOT NULL CHECK (name ~ '^[A-Za-z_][A-Za-z0-9_]{0,127}$'),
    target_worker_id UUID NOT NULL,
    target_worker_name TEXT NOT NULL CHECK (char_length(target_worker_name) BETWEEN 1 AND 63),
    target_hostname TEXT NOT NULL CHECK (char_length(target_hostname) BETWEEN 1 AND 253),
    PRIMARY KEY (deployment_id, name),
    FOREIGN KEY (project_id, deployment_id) REFERENCES worker_deployments(project_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (project_id, target_worker_id) REFERENCES workers(project_id, id) ON DELETE RESTRICT
);

CREATE INDEX worker_deployment_service_bindings_target_idx
    ON worker_deployment_service_bindings (project_id, target_worker_id);

-- +goose Down
DROP TABLE worker_deployment_service_bindings;
ALTER TABLE worker_deployments DROP CONSTRAINT worker_deployments_project_id_id_key;
