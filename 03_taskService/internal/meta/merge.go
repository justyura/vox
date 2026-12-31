package meta

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/justyura/vox/03_taskService/internal/model"
)

var ErrMergeNotDispatched = errors.New("merge has not been dispatched")

// 派发和上报锁同一条父任务。即使 04 领到消息后立即上报，也能读到派发后的状态。
func lockMergeTask(ctx context.Context, tx pgx.Tx, taskID uuid.UUID) (model.Task, error) {
	task := model.Task{TaskID: taskID}
	err := tx.QueryRow(ctx, `
		SELECT user_id, result_file_id, stage, status FROM tasks WHERE id=$1 FOR UPDATE`, taskID).
		Scan(&task.UserID, &task.OutputFileID, &task.Stage, &task.Status)
	return task, err
}

func (p *Postgres) UpdateMergeStatus(ctx context.Context, taskID uuid.UUID, status string, confirm ConfirmMergeResult) error {
	return pgx.BeginFunc(ctx, p.conn, func(tx pgx.Tx) error {
		task, err := lockMergeTask(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if task.Stage != "merge" || !task.Active() {
			return nil
		}
		if task.Status != model.StatusDispatched && task.Status != model.StatusProcessing {
			return ErrMergeNotDispatched
		}

		// 在锁内确认最终文件。后来的 completed 会看到终态，不会再次调用 02。
		reportedAt := time.Now()
		if status == model.StatusCompleted {
			if err := confirm(ctx, task.UserID, task.OutputFileID); err != nil {
				return err
			}
		}
		return updateStatus(ctx, tx, taskID, "merge", status, reportedAt)
	})
}
