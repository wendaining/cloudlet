-- +goose Up
CREATE TABLE work_runs (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    requested_by UUID NOT NULL REFERENCES users (id),
    agent TEXT NOT NULL CHECK (char_length(agent) BETWEEN 1 AND 64),
    attempt INTEGER NOT NULL CHECK (attempt > 0),
    retries_left INTEGER NOT NULL CHECK (retries_left BETWEEN 0 AND 5),
    state TEXT NOT NULL CHECK (state IN ('queued', 'running', 'waiting', 'succeeded', 'failed', 'interrupted', 'cancelled')),
    summary TEXT NOT NULL,
    lease_hash BYTEA,
    lease_until TIMESTAMPTZ,
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id, task_id, id),
    UNIQUE (task_id, attempt),
    CHECK ((state = 'running') = (lease_until IS NOT NULL)),
    CHECK (state <> 'running' OR (lease_hash IS NOT NULL AND started_at IS NOT NULL)),
    CHECK ((state IN ('queued', 'running')) = (finished_at IS NULL)),
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks (project_id, id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX work_runs_active_idx ON work_runs (task_id) WHERE state IN ('queued', 'running');
CREATE INDEX work_runs_claim_idx ON work_runs (project_id, requested_by, agent, created_at) WHERE state = 'queued';
CREATE INDEX work_runs_expiry_idx ON work_runs (lease_until) WHERE state = 'running';
CREATE INDEX work_runs_project_idx ON work_runs (project_id, created_at DESC, id);
CREATE INDEX work_tasks_wake_idx ON work_tasks (parked_until) WHERE status = 'parked' AND parked_until IS NOT NULL;

ALTER TABLE work_task_events
    ADD COLUMN run_id UUID,
    ADD COLUMN replay_key UUID,
    ADD COLUMN replay_hash BYTEA,
    ADD CONSTRAINT work_task_event_run_fk FOREIGN KEY (project_id, task_id, run_id)
        REFERENCES work_runs (project_id, task_id, id) ON DELETE CASCADE,
    ADD CONSTRAINT work_task_event_replay CHECK ((replay_key IS NULL) = (replay_hash IS NULL)),
    ADD CONSTRAINT work_task_event_receipt UNIQUE (run_id, replay_key);

-- +goose Down
ALTER TABLE work_task_events DROP COLUMN replay_key, DROP COLUMN replay_hash, DROP COLUMN run_id;
DROP INDEX work_tasks_wake_idx;
DROP TABLE work_runs;
