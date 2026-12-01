-- +goose Up
-- One budget window per container. The row is created by the first automatic
-- recovery attempt and removed when a user stops or restarts the container.
-- Keeping it in PostgreSQL preserves the consumed budget across controller
-- restarts.
CREATE TABLE container_recovery_budgets (
    container_id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    window_started_at TIMESTAMPTZ NOT NULL,
    attempts BIGINT NOT NULL CHECK (attempts > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (project_id, container_id) REFERENCES containers (project_id, id) ON DELETE CASCADE
);

-- Every automatic recovery attempt keeps the previous and the new execution so
-- an interrupted recovery can be audited and counted. Attempt rows are audit
-- records; the budget row above holds the current window.
CREATE TABLE container_recovery_attempts (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    container_id UUID NOT NULL,
    operation_id UUID NOT NULL REFERENCES operations (id) ON DELETE RESTRICT,
    attempt BIGINT NOT NULL CHECK (attempt > 0),
    window_started_at TIMESTAMPTZ NOT NULL,
    old_execution_id UUID NOT NULL,
    new_execution_id UUID,
    outcome TEXT NOT NULL CHECK (outcome IN ('in_progress', 'succeeded', 'failed')),
    failure TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    finished_at TIMESTAMPTZ,
    FOREIGN KEY (project_id, container_id) REFERENCES containers (project_id, id) ON DELETE CASCADE,
    UNIQUE (operation_id),
    CHECK ((outcome = 'in_progress') = (finished_at IS NULL)),
    CHECK (outcome <> 'succeeded' OR new_execution_id IS NOT NULL)
);

CREATE INDEX container_recovery_attempts_container_idx
    ON container_recovery_attempts (container_id, started_at DESC);

-- +goose Down
DROP TABLE container_recovery_attempts;
DROP TABLE container_recovery_budgets;
