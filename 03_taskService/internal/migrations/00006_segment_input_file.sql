-- +goose Up
ALTER TABLE task_segments ADD COLUMN input_file_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE;

-- +goose Down
ALTER TABLE task_segments DROP COLUMN input_file_id;
