-- +goose Up
CREATE TABLE work_task_knowledge (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    entry_id UUID NOT NULL,
    entry_version INTEGER NOT NULL CHECK (entry_version > 0),
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    source_task_id UUID,
    created_by UUID NOT NULL REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id, task_id, entry_id),
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, entry_id) REFERENCES work_knowledge_entries(project_id, id),
    FOREIGN KEY (project_id, source_task_id) REFERENCES work_tasks(project_id, id),
    CHECK (char_length(title) + char_length(body) <= 16000)
);
-- +goose Down
DROP TABLE work_task_knowledge;
