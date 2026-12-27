-- +goose Up
CREATE TABLE task_stage_timings (
    task_id uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    stage varchar(20) NOT NULL,
    dispatched_at timestamptz,
    started_at timestamptz,
    completed_at timestamptz,
    PRIMARY KEY (task_id, stage)
);

-- +goose Down
DROP TABLE task_stage_timings;
