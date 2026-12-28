-- +goose Up
ALTER TABLE task_segments ADD COLUMN result_file_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE;

-- +goose Down
ALTER TABLE task_segments DROP COLUMN result_file_id;
