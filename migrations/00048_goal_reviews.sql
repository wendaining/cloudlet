-- +goose Up
ALTER TABLE work_goals
    ADD COLUMN review_agent TEXT NOT NULL DEFAULT '',
    ADD COLUMN review_minutes INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN review_next_at TIMESTAMPTZ,
    ADD COLUMN review_count INTEGER NOT NULL DEFAULT 0 CHECK (review_count >= 0),
    ADD COLUMN review_last_task_id UUID,
    ADD CONSTRAINT work_goals_last_review_fk
        FOREIGN KEY (project_id, review_last_task_id) REFERENCES work_tasks(project_id, id),
    ADD CONSTRAINT work_goals_review_check CHECK (
        (review_next_at IS NULL AND review_minutes=0 AND review_agent='')
        OR (review_next_at IS NOT NULL AND review_minutes BETWEEN 1 AND 525600
            AND status='active' AND review_agent<>'' AND owner_id IS NOT NULL)
    );

CREATE INDEX work_goals_review_due_idx ON work_goals (review_next_at, id) WHERE review_next_at IS NOT NULL;
CREATE TABLE work_goal_cycles (
    project_id UUID NOT NULL,
    goal_id UUID NOT NULL,
    task_id UUID NOT NULL UNIQUE,
    cycle INTEGER NOT NULL CHECK (cycle>0),
    scheduled_for TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (goal_id, cycle),
    FOREIGN KEY (project_id, goal_id) REFERENCES work_goals (project_id,id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, task_id) REFERENCES work_tasks (project_id,id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE work_goal_cycles;
DROP INDEX work_goals_review_due_idx;
ALTER TABLE work_goals DROP COLUMN review_agent, DROP COLUMN review_minutes, DROP COLUMN review_next_at,
    DROP COLUMN review_count, DROP COLUMN review_last_task_id;
