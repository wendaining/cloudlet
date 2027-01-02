-- +goose Up
ALTER TABLE work_plans ADD COLUMN base_commit TEXT;
ALTER TABLE work_checks ADD COLUMN run_id UUID,
    ADD CONSTRAINT work_checks_run_fk FOREIGN KEY (project_id, task_id, run_id) REFERENCES work_runs (project_id, task_id, id) ON DELETE CASCADE;

CREATE TABLE work_records (
    seq BIGSERIAL UNIQUE,
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    run_id UUID NOT NULL,
    actor_id UUID NOT NULL REFERENCES users(id),
    agent TEXT NOT NULL,
    event JSONB NOT NULL,
    commit_sha TEXT,
    parents JSONB,
    digest TEXT NOT NULL,
    screenshot TEXT NOT NULL DEFAULT '',
    verified_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY (project_id, task_id, run_id) REFERENCES work_runs(project_id,task_id,id) ON DELETE CASCADE
);
CREATE INDEX work_records_task ON work_records(project_id,task_id,seq DESC);
CREATE UNIQUE INDEX work_records_commit ON work_records(task_id,commit_sha) WHERE commit_sha IS NOT NULL;

CREATE TABLE work_readers (
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    actor_id UUID NOT NULL REFERENCES users(id),
    user_id UUID NOT NULL,
    PRIMARY KEY(project_id,task_id,actor_id,user_id),
    FOREIGN KEY (project_id,task_id) REFERENCES work_tasks(project_id,id) ON DELETE CASCADE,
    FOREIGN KEY (project_id,user_id) REFERENCES project_members(project_id,user_id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE work_readers;
DROP TABLE work_records;
ALTER TABLE work_checks DROP COLUMN run_id;
ALTER TABLE work_plans DROP COLUMN base_commit;
