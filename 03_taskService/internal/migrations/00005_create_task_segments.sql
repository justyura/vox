-- +goose Up
CREATE TABLE task_segments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    segment_index integer NOT NULL CHECK (segment_index >= 0),
    start_ms bigint NOT NULL CHECK (start_ms >= 0),
    end_ms bigint NOT NULL CHECK (end_ms > start_ms),
    status varchar(20) NOT NULL DEFAULT 'pending',
    UNIQUE (task_id, segment_index)
);

-- +goose Down
DROP TABLE task_segments;
