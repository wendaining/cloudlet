-- +goose Up
CREATE TABLE work_task_watches (
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    user_id UUID NOT NULL,
    after_event_id BIGINT NOT NULL CHECK (after_event_id >= 0),
    read_through BIGINT NOT NULL CHECK (read_through >= after_event_id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (user_id, task_id),
    FOREIGN KEY (project_id, user_id) REFERENCES project_members(project_id, user_id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks(project_id, id) ON DELETE CASCADE
);
CREATE INDEX work_task_watches_user_idx ON work_task_watches (user_id, created_at DESC, task_id DESC);
CREATE INDEX work_requests_history_idx ON work_requests (recipient_id, resolved_at DESC, id DESC) WHERE resolved_at IS NOT NULL;
CREATE INDEX work_requests_handled_idx ON work_requests (resolved_by, resolved_at DESC, id DESC) WHERE resolved_at IS NOT NULL;

-- +goose Down
DROP INDEX work_requests_handled_idx;
DROP INDEX work_requests_history_idx;
DROP TABLE work_task_watches;
