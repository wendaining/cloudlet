-- +goose Up
CREATE TABLE work_plans (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    created_by UUID NOT NULL REFERENCES users (id),
    request_id UUID NOT NULL,
    request_hash BYTEA NOT NULL,
    title TEXT NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 200),
    instructions TEXT NOT NULL DEFAULT '',
    agents JSONB NOT NULL CHECK (jsonb_typeof(agents) = 'array' AND jsonb_array_length(agents) BETWEEN 1 AND 32),
    max_parallel INTEGER NOT NULL CHECK (max_parallel BETWEEN 1 AND 32),
    state TEXT NOT NULL CHECK (state IN ('running', 'paused', 'stopped')),
    version INTEGER NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id, id),
    UNIQUE (project_id, created_by, request_id)
);
CREATE INDEX work_plans_project_idx ON work_plans(project_id, created_at DESC, id DESC);

CREATE TABLE work_plan_tasks (
    project_id UUID NOT NULL,
    plan_id UUID NOT NULL,
    task_id UUID PRIMARY KEY,
    task_key TEXT NOT NULL CHECK (char_length(task_key) BETWEEN 1 AND 64),
    position INTEGER NOT NULL CHECK (position BETWEEN 1 AND 200),
    agent TEXT NOT NULL DEFAULT '',
    UNIQUE (plan_id, task_key),
    UNIQUE (plan_id, position),
    FOREIGN KEY (project_id, plan_id) REFERENCES work_plans(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks(project_id, id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE work_plan_tasks;
DROP TABLE work_plans;
