-- +goose Up
ALTER TABLE container_executions
    ADD COLUMN volume_read_only BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN volume_source_container TEXT NOT NULL DEFAULT '',
    DROP CONSTRAINT container_executions_volume_check,
    ADD CONSTRAINT container_executions_volume_check CHECK (
        (volume_name = '' AND volume_mount_path = '' AND volume_directory = ''
            AND NOT volume_read_only AND volume_source_container = '')
        OR
        (NOT volume_read_only AND volume_source_container = ''
            AND char_length(volume_name) BETWEEN 1 AND 255
            AND volume_name = btrim(volume_name)
            AND volume_mount_path LIKE '/%'
            AND char_length(volume_mount_path) BETWEEN 1 AND 4096
            AND volume_mount_path = btrim(volume_mount_path)
            AND char_length(volume_directory) BETWEEN 1 AND 255
            AND volume_directory = btrim(volume_directory))
        OR
        (volume_read_only
            AND char_length(volume_name) BETWEEN 1 AND 255
            AND volume_name = btrim(volume_name)
            AND volume_mount_path LIKE '/%'
            AND char_length(volume_mount_path) BETWEEN 1 AND 4096
            AND volume_mount_path = btrim(volume_mount_path)
            AND char_length(volume_directory) BETWEEN 1 AND 255
            AND volume_directory = btrim(volume_directory)
            AND char_length(volume_source_container) BETWEEN 1 AND 63
            AND volume_source_container = btrim(volume_source_container))
    );

-- A read-only mount shares the source volume without becoming a writer. Only a
-- writable running execution reserves exclusive write access to one volume.
DROP INDEX container_executions_running_volume_idx;
CREATE UNIQUE INDEX container_executions_running_volume_idx
    ON container_executions (volume_name)
    WHERE state = 'running' AND volume_name <> '' AND NOT volume_read_only;

-- +goose Down
DROP INDEX container_executions_running_volume_idx;
CREATE UNIQUE INDEX container_executions_running_volume_idx
    ON container_executions (volume_name)
    WHERE state = 'running' AND volume_name <> '';

ALTER TABLE container_executions
    DROP CONSTRAINT container_executions_volume_check,
    ADD CONSTRAINT container_executions_volume_check CHECK (
        (volume_name = '' AND volume_mount_path = '' AND volume_directory = '')
        OR
        (char_length(volume_name) BETWEEN 1 AND 255
            AND volume_name = btrim(volume_name)
            AND volume_mount_path LIKE '/%'
            AND char_length(volume_mount_path) BETWEEN 1 AND 4096
            AND volume_mount_path = btrim(volume_mount_path)
            AND char_length(volume_directory) BETWEEN 1 AND 255
            AND volume_directory = btrim(volume_directory))
    ),
    DROP COLUMN volume_source_container,
    DROP COLUMN volume_read_only;
