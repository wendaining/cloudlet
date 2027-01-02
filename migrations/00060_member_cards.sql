-- +goose Up
ALTER TABLE work_plan_tasks
 ADD COLUMN assignee_id UUID REFERENCES users(id),
 ADD COLUMN accepted_at TIMESTAMPTZ,
 ADD CONSTRAINT work_plan_member_accept CHECK (accepted_at IS NULL OR assignee_id IS NOT NULL),
 ADD CONSTRAINT work_plan_member_agent CHECK (assignee_id IS NULL OR accepted_at IS NOT NULL OR agent='');
CREATE INDEX work_plan_member_idx ON work_plan_tasks(project_id,assignee_id) WHERE assignee_id IS NOT NULL;

-- +goose Down
ALTER TABLE work_plan_tasks DROP COLUMN accepted_at, DROP COLUMN assignee_id;
