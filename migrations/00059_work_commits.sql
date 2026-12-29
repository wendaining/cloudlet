-- +goose Up
ALTER TABLE work_runs ADD COLUMN git_commit TEXT
    CHECK (git_commit IS NULL OR (git_commit ~ '^([0-9a-f]{40}|[0-9a-f]{64})$' AND state IN ('waiting','succeeded')));
ALTER TABLE work_tasks ADD COLUMN git_commit TEXT
    CHECK (git_commit IS NULL OR (git_commit ~ '^([0-9a-f]{40}|[0-9a-f]{64})$' AND status='done'));

-- +goose Down
ALTER TABLE work_tasks DROP COLUMN git_commit;
ALTER TABLE work_runs DROP COLUMN git_commit;
