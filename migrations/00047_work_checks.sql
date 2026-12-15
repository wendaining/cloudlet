-- +goose Up
CREATE TABLE work_checks (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    task_id UUID NOT NULL,
    actor_id UUID NOT NULL REFERENCES users(id),
    site_name TEXT NOT NULL,
    site_id UUID NOT NULL,
    version_id UUID NOT NULL,
    artifact_digest TEXT NOT NULL,
    host TEXT NOT NULL,
    revision TIMESTAMPTZ NOT NULL,
    instance TEXT NOT NULL,
    schema_version BIGINT NOT NULL,
    verifier TEXT NOT NULL,
    requirement_digest TEXT NOT NULL,
    expected_text TEXT NOT NULL CHECK (char_length(expected_text) BETWEEN 1 AND 500),
    status_code INTEGER NOT NULL CHECK (status_code BETWEEN 100 AND 599),
    response_digest TEXT NOT NULL,
    passed BOOLEAN NOT NULL,
    checked_at TIMESTAMPTZ NOT NULL,
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks(project_id, id) ON DELETE CASCADE
);

-- Historical versions may be removed by site retention.
CREATE INDEX work_checks_history_idx ON work_checks (project_id, task_id, checked_at DESC, id DESC);

-- +goose Down
DROP TABLE work_checks;
