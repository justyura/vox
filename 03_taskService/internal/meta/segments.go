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

		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM task_segments WHERE task_id=$1)`, taskID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if err := insertSegments(ctx, tx, taskID, segments); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT id, input_file_id, segment_index, start_ms, end_ms
			FROM task_segments WHERE task_id=$1 ORDER BY segment_index`, taskID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var u model.SegmentUpload
			var part model.Segment
			if err := rows.Scan(&u.SegmentID, &u.FileID, &part.Index, &part.StartMS, &part.EndMS); err != nil {
				return err
			}
			if len(uploads) >= len(segments) || part != segments[len(uploads)] {
				return ErrSegmentConflict
			}
			u.Index = part.Index
			uploads = append(uploads, u)
		}
		if rows.Err() != nil {
			return rows.Err()
		}
		if len(uploads) != len(segments) {
			return ErrSegmentConflict
		}
		return nil
	})
	if err != nil {
		return uuid.Nil, nil, err
	}
	return owner, uploads, nil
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
