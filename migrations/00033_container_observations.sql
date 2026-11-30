-- +goose Up
ALTER TABLE container_executions
    ADD COLUMN observed_state TEXT NOT NULL DEFAULT '',
    ADD COLUMN observed_at TIMESTAMPTZ,
    ADD COLUMN observation_version BIGINT NOT NULL DEFAULT 0,
    ADD CONSTRAINT container_executions_observed_state_check CHECK (
        observed_state IN ('', 'created', 'running', 'paused', 'restarting', 'removing', 'exited', 'dead', 'absent')
    );

CREATE INDEX container_executions_docker_container_idx
    ON container_executions (docker_container_id)
    WHERE docker_container_id <> '';

-- +goose Down
DROP INDEX container_executions_docker_container_idx;
ALTER TABLE container_executions
    DROP CONSTRAINT container_executions_observed_state_check,
    DROP COLUMN observation_version,
    DROP COLUMN observed_at,
    DROP COLUMN observed_state;
