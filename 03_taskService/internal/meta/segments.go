package meta

import (
	"context"

	"github.com/google/uuid"
	"github.com/justyura/vox/03_taskService/internal/model"
)

// CreateSegments 一次写入整批切片。重复上报时保留已有子任务的 ID、时间范围和状态。
func (p *Postgres) CreateSegments(ctx context.Context, taskID uuid.UUID, segments []model.Segment) error {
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

	_, err := p.conn.Exec(ctx, `
		INSERT INTO task_segments (task_id, segment_index, start_ms, end_ms)
		SELECT $1, segment_index, start_ms, end_ms
		FROM unnest($2::integer[], $3::bigint[], $4::bigint[]) AS s(segment_index, start_ms, end_ms)
		ORDER BY segment_index
		ON CONFLICT (task_id, segment_index) DO NOTHING`, taskID, indexes, starts, ends)
	return err
}
