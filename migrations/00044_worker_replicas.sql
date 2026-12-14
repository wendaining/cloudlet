-- +goose Up
ALTER TABLE worker_deployments
    ADD COLUMN desired_replicas INTEGER NOT NULL DEFAULT 1 CHECK (desired_replicas BETWEEN 1 AND 64),
    ADD COLUMN environment_files JSONB NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(environment_files) = 'object');

ALTER TABLE worker_executions DROP CONSTRAINT worker_executions_deployment_id_key;
ALTER TABLE worker_executions
    ADD COLUMN target TEXT NOT NULL DEFAULT '',
    ADD COLUMN operation_id UUID REFERENCES operations(id) ON DELETE RESTRICT;

UPDATE worker_executions AS execution
SET operation_id = deployment.operation_id
FROM worker_deployments AS deployment
WHERE deployment.id = execution.deployment_id;

UPDATE worker_executions AS execution
SET target = route.target
FROM workers AS worker
JOIN project_routes AS route
  ON route.project_id = worker.project_id
 AND route.resource = worker.id::text
 AND route.path_prefix = '/'
 AND route.static_site_version_id IS NULL
WHERE worker.active_deployment_id = execution.deployment_id
  AND worker.id = execution.worker_id
  AND worker.project_id = execution.project_id;

ALTER TABLE worker_executions
    ALTER COLUMN operation_id SET NOT NULL,
    ADD CONSTRAINT worker_executions_target_check CHECK (target = '' OR target LIKE 'http://%' OR target LIKE 'https://%'),
    DROP CONSTRAINT worker_executions_state_check,
    ADD CONSTRAINT worker_executions_state_check CHECK (state IN ('pending', 'running', 'draining', 'stopped'));

CREATE INDEX worker_executions_deployment_idx ON worker_executions (project_id, deployment_id, generation);
CREATE INDEX worker_executions_operation_idx ON worker_executions (operation_id);

ALTER TABLE worker_activations
    ADD COLUMN previous_targets JSONB NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(previous_targets) = 'array');

UPDATE worker_activations
SET previous_targets = jsonb_build_array(previous_target)
WHERE previous_target <> '';

CREATE TABLE project_route_targets (
    route_id UUID NOT NULL REFERENCES project_routes(id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL CHECK (ordinal >= 0),
    target TEXT NOT NULL CHECK (target LIKE 'http://%' OR target LIKE 'https://%'),
    PRIMARY KEY (route_id, ordinal),
    UNIQUE (route_id, target)
);

CREATE TABLE worker_scales (
    operation_id UUID PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    project_id UUID NOT NULL,
    worker_id UUID NOT NULL,
    deployment_id UUID NOT NULL,
    desired_replicas INTEGER NOT NULL CHECK (desired_replicas BETWEEN 1 AND 64),
    failure_kind TEXT NOT NULL DEFAULT '' CHECK (failure_kind IN ('', 'capacity', 'runtime', 'conflict', 'internal')),
    failure TEXT NOT NULL DEFAULT '',
    FOREIGN KEY (project_id, worker_id) REFERENCES workers(project_id, id),
    FOREIGN KEY (project_id, worker_id, deployment_id) REFERENCES worker_deployments(project_id, worker_id, id)
);

-- +goose Down
DROP TABLE worker_scales;
DROP TABLE project_route_targets;
ALTER TABLE worker_activations DROP COLUMN previous_targets;
DROP INDEX worker_executions_operation_idx;
DROP INDEX worker_executions_deployment_idx;
ALTER TABLE worker_executions
    DROP CONSTRAINT worker_executions_state_check,
    ADD CONSTRAINT worker_executions_state_check CHECK (state IN ('pending', 'running', 'stopped')),
    DROP CONSTRAINT worker_executions_target_check,
    DROP COLUMN operation_id,
    DROP COLUMN target;
ALTER TABLE worker_executions ADD CONSTRAINT worker_executions_deployment_id_key UNIQUE (deployment_id);
ALTER TABLE worker_deployments
    DROP COLUMN environment_files,
    DROP COLUMN desired_replicas;
