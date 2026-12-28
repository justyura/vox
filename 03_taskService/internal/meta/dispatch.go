package meta

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/justyura/vox/03_taskService/internal/model"
)

var ErrSegmentDispatchNotReady = errors.New("task is not ready to dispatch segments")

// DispatchNextSegment locks the parent so concurrent calls send its segments in order.
// Commit each successful send separately so an error leaves earlier progress intact.
func (p *Postgres) DispatchNextSegment(ctx context.Context, taskID uuid.UUID, send func(model.SegmentJob) error) (bool, error) {
	var sent bool
	err := pgx.BeginFunc(ctx, p.conn, func(tx pgx.Tx) error {
		var job model.SegmentJob
		var stage, status string
		err := tx.QueryRow(ctx, `
			SELECT user_id, language, stage, status FROM tasks WHERE id=$1 FOR UPDATE`, taskID).
			Scan(&job.UserID, &job.Language, &stage, &status)
		if err != nil {
			return err
		}
		// 最后一片可能在派发循环再次检查之前就已完成。
		if stage == "merge" {
			return nil
		}
		if stage != "transcribe-long" || status != model.StatusPending {
			return ErrSegmentDispatchNotReady
		}

		// 04 可能在派发事务提交前就上报。锁住当前切片，让上报读到派发后的状态。
		err = tx.QueryRow(ctx, `
			SELECT id, input_file_id, result_file_id FROM task_segments
			WHERE task_id=$1 AND status=$2 ORDER BY segment_index LIMIT 1 FOR UPDATE`, taskID, model.StatusPending).
			Scan(&job.SegmentID, &job.InputFileID, &job.ResultFileID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := send(job); err != nil {
			return err
		}

		// A successful publish followed by a failed commit can still be retried with the same IDs.
		_, err = tx.Exec(ctx, `UPDATE task_segments SET status=$2 WHERE id=$1`, job.SegmentID, model.StatusDispatched)
		sent = err == nil
		return err
	})
	return sent && err == nil, err
}
