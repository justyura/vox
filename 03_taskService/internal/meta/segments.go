package meta

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/justyura/vox/03_taskService/internal/model"
)

// CreateSegments 一次写入整批切片。重复上报时保留已有子任务的 ID、时间范围和状态。
func (p *Postgres) CreateSegments(ctx context.Context, taskID uuid.UUID, segments []model.Segment) error {
	return insertSegments(ctx, p.conn, taskID, segments)
}

type segmentWriter interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func insertSegments(ctx context.Context, db segmentWriter, taskID uuid.UUID, segments []model.Segment) error {
	if len(segments) == 0 {
		return nil
	}
	indexes := make([]int, len(segments))
	starts := make([]int64, len(segments))
	ends := make([]int64, len(segments))
	for i, segment := range segments {
		indexes[i] = segment.Index
		starts[i] = segment.StartMS
		ends[i] = segment.EndMS
	}

	_, err := db.Exec(ctx, `
		INSERT INTO task_segments (task_id, segment_index, start_ms, end_ms)
		SELECT $1, segment_index, start_ms, end_ms
		FROM unnest($2::integer[], $3::bigint[], $4::bigint[]) AS s(segment_index, start_ms, end_ms)
		ORDER BY segment_index
		ON CONFLICT (task_id, segment_index) DO NOTHING`, taskID, indexes, starts, ends)
	return err
}

var ErrSegmentConflict = errors.New("task not processing transcode or segment plan changed")

// 同一父任务的并发请求串行核对切片方案。提交后再向 02 申请地址，避免在事务里等待网络。
func (p *Postgres) PrepareSegments(ctx context.Context, taskID uuid.UUID, segments []model.Segment) (uuid.UUID, []model.SegmentUpload, error) {
	var owner uuid.UUID
	var uploads []model.SegmentUpload
	err := pgx.BeginFunc(ctx, p.conn, func(tx pgx.Tx) error {
		var stage, state string
		err := tx.QueryRow(ctx, `SELECT user_id, stage, status FROM tasks WHERE id=$1 FOR UPDATE`, taskID).Scan(&owner, &stage, &state)
		if err != nil {
			return err
		}
		if stage != "transcode" || state != model.StatusProcessing {
			return ErrSegmentConflict
		}

		// 已有清单时只核对，不能让一次重试追加新的切片。
		var exists bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM task_segments WHERE task_id=$1)`, taskID).Scan(&exists)
		if err != nil {
			return err
		}
		if !exists {
			if err := insertSegments(ctx, tx, taskID, segments); err != nil {
				return err
			}
		}
		uploads, err = matchSegmentUploads(ctx, tx, taskID, segments)
		return err
	})
	if err != nil {
		return uuid.Nil, nil, err
	}
	return owner, uploads, nil
}

// 按编号对照数据库中的时间范围，只返回与原方案一致的上传信息。
func matchSegmentUploads(ctx context.Context, tx pgx.Tx, taskID uuid.UUID, segments []model.Segment) ([]model.SegmentUpload, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, input_file_id, segment_index, start_ms, end_ms
		FROM task_segments WHERE task_id=$1 ORDER BY segment_index`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	uploads := make([]model.SegmentUpload, 0, len(segments))
	for rows.Next() {
		var upload model.SegmentUpload
		var stored model.Segment
		err := rows.Scan(&upload.SegmentID, &upload.FileID, &stored.Index, &stored.StartMS, &stored.EndMS)
		if err != nil {
			return nil, err
		}
		i := len(uploads)
		if i >= len(segments) || stored != segments[i] {
			return nil, ErrSegmentConflict
		}
		upload.Index = stored.Index
		uploads = append(uploads, upload)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(uploads) != len(segments) {
		return nil, ErrSegmentConflict
	}
	return uploads, nil
}

// FOR SHARE 等待这片的派发事务提交。查询结束即释放锁，向 02 确认文件时不持锁。
func (p *Postgres) GetSegmentState(ctx context.Context, segmentID uuid.UUID) (model.SegmentState, error) {
	var part model.SegmentState
	err := p.conn.QueryRow(ctx, `
		SELECT t.user_id, s.result_file_id, s.status, t.stage, t.status
		FROM task_segments s JOIN tasks t ON t.id = s.task_id
		WHERE s.id = $1 FOR SHARE OF s`, segmentID).
		Scan(&part.UserID, &part.ResultFileID, &part.Status, &part.ParentStage, &part.ParentStatus)
	return part, err
}

// 确认文件期间可能有其他上报先完成。写入时再次核对状态，避免迟到的消息覆盖结果。
func (p *Postgres) UpdateSegmentStatus(ctx context.Context, segmentID uuid.UUID, stage, status string) error {
	const update = `
		UPDATE task_segments s SET status = $3
		FROM tasks t
		WHERE s.id = $1 AND s.status IN ('dispatched', 'processing')
		  AND t.id = s.task_id AND t.stage = $2 AND t.status NOT IN ('completed', 'failed')`
	if status != model.StatusCompleted {
		_, err := p.conn.Exec(ctx, update, segmentID, stage, status)
		return err
	}

	return pgx.BeginFunc(ctx, p.conn, func(tx pgx.Tx) error {
		// 同一任务的完成上报先锁父任务，避免最后两片同时检查时都看不到对方的提交。
		var taskID uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT t.id FROM tasks t JOIN task_segments s ON s.task_id = t.id
			WHERE s.id = $1 FOR UPDATE OF t`, segmentID).Scan(&taskID)
		if err != nil {
			return err
		}
		result, err := tx.Exec(ctx, update, segmentID, stage, status)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}

		// 按切片记录判断是否收齐。只切换阶段，等合并成功后再结束父任务。
		_, err = tx.Exec(ctx, `
			UPDATE tasks SET stage = 'merge'
			WHERE id = $1 AND stage = 'transcribe-long' AND status = 'pending'
			  AND NOT EXISTS (
				  SELECT 1 FROM task_segments WHERE task_id = $1 AND status <> 'completed'
			  )`, taskID)
		return err
	})
}

func (p *Postgres) SegmentFileIDs(ctx context.Context, taskID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := p.conn.Query(ctx, `SELECT input_file_id FROM task_segments WHERE task_id=$1 ORDER BY segment_index`, taskID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// 只推进已核对过的切片清单。尚未派发消息，不能提前记录转写派发时间。
func (p *Postgres) FinishSegmentUploads(ctx context.Context, taskID uuid.UUID, files []uuid.UUID, at time.Time) (bool, error) {
	result, err := p.conn.Exec(ctx, `
		WITH advanced AS (
			UPDATE tasks SET stage='transcribe-long', status='pending'
			WHERE id=$1 AND stage='transcode' AND status='processing'
			  AND cardinality($2::uuid[]) > 0
			  AND $2::uuid[] = ARRAY(SELECT input_file_id FROM task_segments WHERE task_id=$1 ORDER BY segment_index)
			RETURNING id
		)
		INSERT INTO task_stage_timings (task_id, stage, completed_at)
		SELECT id, 'transcode', $3 FROM advanced
		ON CONFLICT (task_id, stage) DO UPDATE SET
			completed_at = COALESCE(task_stage_timings.completed_at, EXCLUDED.completed_at)`, taskID, files, at)
	return result.RowsAffected() > 0, err
}
