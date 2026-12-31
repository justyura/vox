package meta

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/justyura/vox/03_taskService/internal/model"
)

type Postgres struct {
	conn *pgxpool.Pool
}

func NewPostgres(ctx context.Context, databaseURL string) (*Postgres, error) {
	conn, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	return &Postgres{conn: conn}, nil
}

func (p *Postgres) Create(ctx context.Context, t *model.Task) error {
	_, err := p.conn.Exec(ctx,
		`INSERT INTO tasks (id, task_type, stage, language, user_id, input_file_id, result_file_id, status)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		t.TaskID, t.Type, t.Stage, t.Language, t.UserID, t.InputFileID, t.OutputFileID, t.Status)
	return err
}

func (p *Postgres) UpdateStatus(ctx context.Context, taskID uuid.UUID, stage, status string, at time.Time) error {
	return updateStatus(ctx, p.conn, taskID, stage, status, at)
}

// 普通上报和派发事务共用同一条 SQL，同时写入状态和阶段时间。
func updateStatus(ctx context.Context, db sqlExecutor, taskID uuid.UUID, stage, status string, at time.Time) error {
	_, err := db.Exec(ctx, `
		WITH updated AS (
			UPDATE tasks
			SET status = $3::varchar,
			    -- 合并事务可能先等锁、再确认文件，结束时间取写入时刻而非事务开始时刻。
			    finished_at = CASE WHEN $3 IN ('completed', 'failed') THEN statement_timestamp() ELSE finished_at END
			WHERE id = $1 AND stage = $2 AND status <> 'completed'
			RETURNING id, stage, status
		)
		INSERT INTO task_stage_timings (task_id, stage, dispatched_at, started_at, completed_at)
		SELECT id, stage,
		       CASE WHEN status = 'dispatched' THEN $4::timestamptz END,
		       CASE WHEN status = 'processing' THEN $4::timestamptz END,
		       CASE WHEN status = 'completed' THEN $4::timestamptz END
		FROM updated
		WHERE status IN ('dispatched', 'processing', 'completed')
		ON CONFLICT (task_id, stage) DO UPDATE SET
		    dispatched_at = COALESCE(task_stage_timings.dispatched_at, EXCLUDED.dispatched_at),
		    started_at = COALESCE(task_stage_timings.started_at, EXCLUDED.started_at),
		    completed_at = COALESCE(task_stage_timings.completed_at, EXCLUDED.completed_at)`,
		taskID, stage, status, at)
	return err
}

func (p *Postgres) Advance(ctx context.Context, taskID uuid.UUID, fromStage, toStage string, outputFileID uuid.UUID, completedAt, dispatchedAt time.Time) (bool, error) {
	// Finish the old stage and timestamp dispatch of the new stage together.
	result, err := p.conn.Exec(ctx, `
		WITH advanced AS (
			UPDATE tasks
			SET stage = $3, transcoded_file_id = result_file_id, result_file_id = $4, status = 'dispatched'
			WHERE id = $1 AND stage = $2 AND status <> 'completed'
			RETURNING id
		)
		INSERT INTO task_stage_timings (task_id, stage, completed_at, dispatched_at)
		SELECT id, $2, $5::timestamptz, NULL FROM advanced
		UNION ALL
		SELECT id, $3, NULL, $6::timestamptz FROM advanced
		ON CONFLICT (task_id, stage) DO UPDATE SET
		    completed_at = COALESCE(task_stage_timings.completed_at, EXCLUDED.completed_at),
		    dispatched_at = COALESCE(task_stage_timings.dispatched_at, EXCLUDED.dispatched_at)`,
		taskID, fromStage, toStage, outputFileID, completedAt, dispatchedAt)
	return result.RowsAffected() > 0, err
}

func (p *Postgres) Get(ctx context.Context, taskID uuid.UUID) (model.Task, error) {
	var t model.Task
	err := p.conn.QueryRow(ctx,
		`SELECT id, task_type, stage, language, user_id, input_file_id, result_file_id, status, created_at, finished_at
			 FROM tasks WHERE id=$1`, taskID).
		Scan(&t.TaskID, &t.Type, &t.Stage, &t.Language, &t.UserID, &t.InputFileID, &t.OutputFileID, &t.Status, &t.CreatedAt, &t.FinishedAt)
	return t, err
}

func (p *Postgres) List(ctx context.Context, userID uuid.UUID) ([]model.Task, error) {
	rows, err := p.conn.Query(ctx,
		`SELECT id, task_type, stage, language, user_id, input_file_id, result_file_id, status, created_at, finished_at
			 FROM tasks WHERE user_id=$1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tasks := make([]model.Task, 0)
	for rows.Next() {
		var t model.Task
		if err := rows.Scan(&t.TaskID, &t.Type, &t.Stage, &t.Language, &t.UserID, &t.InputFileID, &t.OutputFileID, &t.Status, &t.CreatedAt, &t.FinishedAt); err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

func (p *Postgres) ListByInput(ctx context.Context, userID, inputFileID uuid.UUID) ([]model.Task, error) {
	rows, err := p.conn.Query(ctx,
		`SELECT id, status, created_at, result_file_id, transcoded_file_id
			 FROM tasks WHERE user_id=$1 AND input_file_id=$2`, userID, inputFileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tasks := make([]model.Task, 0)
	for rows.Next() {
		var t model.Task
		if err := rows.Scan(&t.TaskID, &t.Status, &t.CreatedAt, &t.OutputFileID, &t.TranscodedFileID); err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

func (p *Postgres) DeleteByInput(ctx context.Context, userID, inputFileID uuid.UUID) error {
	_, err := p.conn.Exec(ctx, `DELETE FROM tasks WHERE user_id=$1 AND input_file_id=$2`, userID, inputFileID)
	return err
}
