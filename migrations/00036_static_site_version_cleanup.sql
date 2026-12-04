-- +goose Up
ALTER TABLE static_site_versions ADD COLUMN cleanup_pending BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM static_site_versions WHERE cleanup_pending) THEN
        RAISE EXCEPTION 'finish pending static site cleanups before downgrading';
    END IF;
END;
$$;
-- +goose StatementEnd
ALTER TABLE static_site_versions DROP COLUMN cleanup_pending;
