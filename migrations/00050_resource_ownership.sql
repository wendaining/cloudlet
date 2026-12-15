-- +goose Up
ALTER TABLE work_resources ADD COLUMN owner_since TIMESTAMPTZ;
UPDATE work_resources SET owner_since=updated_at;
ALTER TABLE work_resources ALTER COLUMN owner_since SET NOT NULL;

-- +goose Down
ALTER TABLE work_resources DROP COLUMN owner_since;
