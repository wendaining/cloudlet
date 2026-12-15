-- +goose Up
CREATE TABLE work_evaluations (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    created_by UUID NOT NULL REFERENCES users(id),
    correction_event_id BIGINT NOT NULL REFERENCES work_task_events(id),
    correction TEXT NOT NULL,
    resource_id UUID NOT NULL,
    site_name TEXT NOT NULL,
    version_id UUID NOT NULL,
    archive_digest TEXT NOT NULL,
    initial_digest TEXT NOT NULL,
    instruction TEXT NOT NULL,
    expected_text TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE(project_id, id),
    FOREIGN KEY (project_id,task_id) REFERENCES work_tasks(project_id,id) ON DELETE CASCADE,
    FOREIGN KEY (project_id,resource_id) REFERENCES work_resources(project_id,id)
);
CREATE INDEX work_evaluations_source_idx ON work_evaluations(project_id,task_id,created_at DESC);

CREATE TABLE work_trials (
    project_id UUID NOT NULL,
    evaluation_id UUID NOT NULL,
    task_id UUID NOT NULL UNIQUE,
    variant TEXT NOT NULL CHECK (variant IN ('baseline','corrected')),
    agent TEXT NOT NULL,
    run_id UUID,
    output_resource_id UUID,
    output_version_id UUID,
    output_site TEXT,
    output_digest TEXT,
    passed BOOLEAN,
    evaluated_at TIMESTAMPTZ,
    PRIMARY KEY (evaluation_id,variant),
    CHECK ((passed IS NULL) = (evaluated_at IS NULL)),
    FOREIGN KEY (project_id,evaluation_id) REFERENCES work_evaluations(project_id,id) ON DELETE CASCADE,
    FOREIGN KEY (project_id,task_id) REFERENCES work_tasks(project_id,id) ON DELETE CASCADE,
    FOREIGN KEY (project_id,task_id,run_id) REFERENCES work_runs(project_id,task_id,id),
    FOREIGN KEY (project_id,output_resource_id) REFERENCES work_resources(project_id,id)
);
-- +goose Down
DROP TABLE work_trials;
DROP TABLE work_evaluations;
