-- +goose Up
CREATE TABLE work_resources (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    source_task_id UUID NOT NULL,
    owner_task_id UUID NOT NULL,
    actor_id UUID NOT NULL REFERENCES users(id),
    kind TEXT NOT NULL CHECK (kind IN ('container','browser','postgres','file')),
    reference TEXT NOT NULL,
    identity TEXT NOT NULL,
    label TEXT NOT NULL,
    reason TEXT NOT NULL,
    temporary BOOLEAN NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('attached','releasing','released','missing','changed')),
    observed TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    version INTEGER NOT NULL CHECK (version>0),
    UNIQUE (project_id,id),
    CHECK (NOT temporary OR kind IN ('container','browser')),
    FOREIGN KEY (project_id,source_task_id) REFERENCES work_tasks(project_id,id) ON DELETE CASCADE,
    FOREIGN KEY (project_id,owner_task_id) REFERENCES work_tasks(project_id,id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX work_resources_live_idx ON work_resources (project_id,kind,reference) WHERE state IN ('attached','releasing');
CREATE INDEX work_resources_owner_idx ON work_resources (project_id,owner_task_id);
CREATE INDEX work_resources_source_idx ON work_resources (project_id,source_task_id);
CREATE INDEX work_resources_cleanup_idx ON work_resources (updated_at,id) WHERE temporary AND state IN ('attached','releasing');

CREATE TABLE work_resource_loans (
    project_id UUID NOT NULL,
    resource_id UUID NOT NULL,
    task_id UUID NOT NULL,
    reason TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY(resource_id,task_id),
    FOREIGN KEY (project_id,resource_id) REFERENCES work_resources(project_id,id) ON DELETE CASCADE,
    FOREIGN KEY (project_id,task_id) REFERENCES work_tasks(project_id,id) ON DELETE CASCADE
);
CREATE INDEX work_resource_loans_task_idx ON work_resource_loans (project_id,task_id);

-- +goose Down
DROP TABLE work_resource_loans;
DROP TABLE work_resources;
