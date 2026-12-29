-- +goose Up
ALTER TABLE work_plan_tasks ADD COLUMN review BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE work_requests
    ADD COLUMN review_run_id UUID,
    ADD COLUMN review_version INTEGER,
    ADD COLUMN verdict TEXT NOT NULL DEFAULT '',
    ADD CONSTRAINT work_requests_review_run_fk FOREIGN KEY (project_id, task_id, review_run_id)
        REFERENCES work_runs(project_id, task_id, id) ON DELETE CASCADE,
    ADD CONSTRAINT work_requests_review_check CHECK (
        (review_run_id IS NULL AND review_version IS NULL AND verdict='')
        OR (review_run_id IS NOT NULL AND review_version IS NOT NULL AND review_version>0
            AND kind='review' AND blocking AND
            ((status='answered' AND verdict IN ('approve','revise')) OR (status<>'answered' AND verdict='')))
    );
CREATE UNIQUE INDEX work_requests_review_run_idx ON work_requests(review_run_id) WHERE review_run_id IS NOT NULL;

-- +goose Down
DROP INDEX work_requests_review_run_idx;
ALTER TABLE work_requests DROP COLUMN review_run_id, DROP COLUMN review_version, DROP COLUMN verdict;
ALTER TABLE work_plan_tasks DROP COLUMN review;
