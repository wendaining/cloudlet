-- +goose Up
CREATE TABLE work_agent_contacts (
  project_id UUID NOT NULL,
  user_id UUID NOT NULL,
  agent TEXT NOT NULL CHECK (char_length(agent) BETWEEN 1 AND 64),
  last_seen_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  PRIMARY KEY (project_id, user_id, agent),
  FOREIGN KEY (project_id,user_id) REFERENCES project_members(project_id,user_id) ON DELETE CASCADE
);
CREATE INDEX work_agent_contacts_time_idx ON work_agent_contacts(last_seen_at);
-- +goose Down
DROP TABLE work_agent_contacts;
