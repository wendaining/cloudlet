-- +goose Up
CREATE TABLE worker_stops (
    operation_id UUID PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    project_id UUID NOT NULL,
    worker_id UUID NOT NULL,
    deployment_id UUID NOT NULL UNIQUE,
    host_id TEXT NOT NULL,
    environment TEXT NOT NULL,
    hostname TEXT NOT NULL,
    targets JSONB NOT NULL CHECK (jsonb_typeof(targets) = 'array'),
    FOREIGN KEY (project_id, worker_id, deployment_id)
        REFERENCES worker_deployments(project_id, worker_id, id)
);
CREATE INDEX worker_stops_project_idx ON worker_stops(project_id, worker_id);
CREATE INDEX worker_stops_controller_idx ON worker_stops(host_id, environment);
-- +goose Down
DROP TABLE worker_stops;
