-- +goose Up
CREATE TABLE work_task_counters (
    project_id UUID PRIMARY KEY REFERENCES projects (id) ON DELETE CASCADE,
    next_number BIGINT NOT NULL CHECK (next_number > 0)
);

CREATE TABLE work_tasks (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    number BIGINT NOT NULL CHECK (number > 0),
    title TEXT NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 200),
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('ready', 'in_progress', 'waiting', 'human_review', 'parked', 'done', 'closed')),
    priority TEXT NOT NULL CHECK (priority IN ('high', 'normal', 'low')),
    next_step TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT '',
    waiting_reason TEXT NOT NULL DEFAULT '',
    closed_reason TEXT NOT NULL DEFAULT '',
    parked_until TIMESTAMPTZ,
    owner_id UUID REFERENCES users (id) ON DELETE SET NULL,
    reviewer_id UUID REFERENCES users (id) ON DELETE SET NULL,
    created_by UUID NOT NULL REFERENCES users (id),
    due_at TIMESTAMPTZ,
    eta_at TIMESTAMPTZ,
    tags JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(tags) = 'array'),
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    version INTEGER NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id, id),
    UNIQUE (project_id, number)
);
CREATE INDEX work_tasks_project_number_idx ON work_tasks (project_id, number DESC);
CREATE INDEX work_tasks_project_status_idx ON work_tasks (project_id, status, number DESC);
CREATE INDEX work_tasks_project_owner_idx ON work_tasks (project_id, owner_id, number DESC);
CREATE INDEX work_tasks_owner_open_idx ON work_tasks (owner_id, number DESC) WHERE status NOT IN ('done', 'closed');

CREATE TABLE work_task_events (
    id BIGSERIAL PRIMARY KEY,
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    actor_id UUID REFERENCES users (id) ON DELETE SET NULL,
    kind TEXT NOT NULL CHECK (char_length(btrim(kind)) BETWEEN 1 AND 64),
    summary TEXT NOT NULL CHECK (char_length(btrim(summary)) BETWEEN 1 AND 500),
    detail TEXT NOT NULL DEFAULT '',
    from_status TEXT,
    to_status TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks (project_id, id) ON DELETE CASCADE
);
CREATE INDEX work_task_events_task_idx ON work_task_events (task_id, id DESC);
CREATE INDEX work_task_events_project_idx ON work_task_events (project_id, id DESC);

CREATE TABLE work_checklist_items (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    position INTEGER NOT NULL CHECK (position > 0),
    title TEXT NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 240),
    completed_at TIMESTAMPTZ,
    completed_by UUID REFERENCES users (id) ON DELETE SET NULL,
    created_by UUID NOT NULL REFERENCES users (id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (task_id, position),
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks (project_id, id) ON DELETE CASCADE
);
CREATE INDEX work_checklist_items_task_idx ON work_checklist_items (task_id, position, id);

CREATE TABLE work_task_dependencies (
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    blocker_task_id UUID NOT NULL,
    created_by UUID NOT NULL REFERENCES users (id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (task_id, blocker_task_id),
    CHECK (task_id <> blocker_task_id),
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks (project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, blocker_task_id) REFERENCES work_tasks (project_id, id) ON DELETE CASCADE
);
CREATE INDEX work_task_dependencies_blocker_idx ON work_task_dependencies (blocker_task_id, task_id);

CREATE TABLE work_requests (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('decision', 'question', 'review', 'fyi')),
    title TEXT NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 200),
    body TEXT NOT NULL CHECK (char_length(btrim(body)) BETWEEN 1 AND 4000),
    options JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(options) = 'array'),
    requester_id UUID NOT NULL REFERENCES users (id),
    recipient_id UUID NOT NULL REFERENCES users (id),
    blocking BOOLEAN NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('open', 'answered', 'withdrawn')),
    answer TEXT NOT NULL DEFAULT '',
    resolved_by UUID REFERENCES users (id) ON DELETE SET NULL,
    resolved_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    CHECK (kind <> 'fyi' OR NOT blocking),
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks (project_id, id) ON DELETE CASCADE
);
CREATE INDEX work_requests_recipient_open_idx ON work_requests (recipient_id, created_at DESC) WHERE status = 'open';
CREATE INDEX work_requests_task_idx ON work_requests (task_id, created_at DESC);

CREATE TABLE work_goals (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    title TEXT NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 200),
    description TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('active', 'paused', 'achieved', 'closed')),
    owner_id UUID REFERENCES users (id) ON DELETE SET NULL,
    due_at TIMESTAMPTZ,
    tags JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(tags) = 'array'),
    version INTEGER NOT NULL DEFAULT 1 CHECK (version > 0),
    created_by UUID NOT NULL REFERENCES users (id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id, id)
);
CREATE INDEX work_goals_project_status_idx ON work_goals (project_id, status, due_at NULLS LAST, created_at DESC);

CREATE TABLE work_goal_tasks (
    project_id UUID NOT NULL,
    goal_id UUID NOT NULL,
    task_id UUID NOT NULL,
    added_by UUID NOT NULL REFERENCES users (id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (goal_id, task_id),
    FOREIGN KEY (project_id, goal_id) REFERENCES work_goals (project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks (project_id, id) ON DELETE CASCADE
);
CREATE INDEX work_goal_tasks_task_idx ON work_goal_tasks (task_id);

CREATE TABLE work_goal_reviews (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    goal_id UUID NOT NULL,
    reviewer_id UUID NOT NULL REFERENCES users (id),
    assessment TEXT NOT NULL CHECK (assessment IN ('on_track', 'at_risk', 'off_track')),
    summary TEXT NOT NULL CHECK (char_length(btrim(summary)) BETWEEN 1 AND 2000),
    next_action TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY (project_id, goal_id) REFERENCES work_goals (project_id, id) ON DELETE CASCADE
);
CREATE INDEX work_goal_reviews_goal_idx ON work_goal_reviews (goal_id, created_at DESC);

CREATE TABLE work_knowledge_entries (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    title TEXT NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 200),
    body TEXT NOT NULL CHECK (char_length(btrim(body)) BETWEEN 1 AND 50000),
    tags JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(tags) = 'array'),
    owner_id UUID REFERENCES users (id) ON DELETE SET NULL,
    source_task_id UUID,
    version INTEGER NOT NULL DEFAULT 1 CHECK (version > 0),
    archived_at TIMESTAMPTZ,
    created_by UUID NOT NULL REFERENCES users (id),
    updated_by UUID NOT NULL REFERENCES users (id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (project_id, id),
    FOREIGN KEY (project_id, source_task_id) REFERENCES work_tasks (project_id, id)
);
CREATE INDEX work_knowledge_project_updated_idx ON work_knowledge_entries (project_id, updated_at DESC);

-- +goose Down
DROP TABLE work_knowledge_entries;
DROP TABLE work_goal_reviews;
DROP TABLE work_goal_tasks;
DROP TABLE work_goals;
DROP TABLE work_requests;
DROP TABLE work_task_dependencies;
DROP TABLE work_checklist_items;
DROP TABLE work_task_events;
DROP TABLE work_tasks;
DROP TABLE work_task_counters;
