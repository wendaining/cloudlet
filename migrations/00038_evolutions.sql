-- +goose Up
CREATE TABLE evolution_runs (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    repo_url TEXT NOT NULL,
    feature_query TEXT NOT NULL DEFAULT '',
    default_verify_command JSONB NOT NULL DEFAULT '[]'::jsonb,
    source TEXT NOT NULL CHECK (source IN ('web', 'mcp', 'api')),
    status TEXT NOT NULL CHECK (status IN ('pending', 'in_progress', 'ready', 'failed')),
    summary TEXT NOT NULL DEFAULT '',
    mirror_ready BOOLEAN NOT NULL DEFAULT FALSE,
    created_by UUID NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (project_id, id)
);

CREATE INDEX evolution_runs_project_created_idx
    ON evolution_runs (project_id, created_at DESC, id DESC);

CREATE TABLE evolution_stages (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    run_id UUID NOT NULL,
    stage_key TEXT NOT NULL,
    ordinal INTEGER NOT NULL CHECK (ordinal >= 0),
    title TEXT NOT NULL,
    summary TEXT NOT NULL DEFAULT '',
    goal TEXT NOT NULL DEFAULT '',
    FOREIGN KEY (project_id, run_id) REFERENCES evolution_runs (project_id, id) ON DELETE CASCADE,
    UNIQUE (run_id, stage_key),
    UNIQUE (run_id, ordinal)
);

CREATE TABLE evolution_commits (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    run_id UUID NOT NULL,
    ordinal INTEGER NOT NULL CHECK (ordinal >= 0),
    commit_sha TEXT NOT NULL,
    short_sha TEXT NOT NULL,
    stage_key TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('minimal_intro', 'evolution', 'current')),
    subject TEXT NOT NULL,
    author TEXT NOT NULL DEFAULT '',
    committed_at TIMESTAMPTZ,
    change_summary TEXT NOT NULL DEFAULT '',
    files_changed INTEGER NOT NULL DEFAULT 0 CHECK (files_changed >= 0),
    insertions INTEGER NOT NULL DEFAULT 0 CHECK (insertions >= 0),
    deletions INTEGER NOT NULL DEFAULT 0 CHECK (deletions >= 0),
    diff_files JSONB NOT NULL DEFAULT '[]'::jsonb,
    FOREIGN KEY (project_id, run_id) REFERENCES evolution_runs (project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (run_id, stage_key) REFERENCES evolution_stages (run_id, stage_key) ON DELETE CASCADE,
    UNIQUE (run_id, commit_sha),
    UNIQUE (run_id, ordinal)
);

CREATE TABLE evolution_checkouts (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    run_id UUID NOT NULL,
    commit_sha TEXT NOT NULL,
    worktree_rel TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('active', 'cleaned')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    cleaned_at TIMESTAMPTZ,
    FOREIGN KEY (project_id, run_id) REFERENCES evolution_runs (project_id, id) ON DELETE CASCADE,
    UNIQUE (run_id, commit_sha)
);

CREATE TABLE evolution_verifications (
    id UUID PRIMARY KEY,
    project_id UUID NOT NULL,
    run_id UUID NOT NULL,
    commit_sha TEXT NOT NULL,
    command JSONB NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('passed', 'failed', 'timed_out')),
    exit_code INTEGER NOT NULL,
    duration_ms BIGINT NOT NULL CHECK (duration_ms >= 0),
    output TEXT NOT NULL DEFAULT '',
    truncated BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (project_id, run_id) REFERENCES evolution_runs (project_id, id) ON DELETE CASCADE
);

CREATE INDEX evolution_verifications_run_commit_idx
    ON evolution_verifications (run_id, commit_sha, created_at DESC);

-- +goose Down
DROP TABLE evolution_verifications;
DROP TABLE evolution_checkouts;
DROP TABLE evolution_commits;
DROP TABLE evolution_stages;
DROP TABLE evolution_runs;
