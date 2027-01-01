//go:build integration

package meta

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/justyura/vox/03_taskService/internal/model"
)

// 同一份清单写入两次，数据库仍只有原来 5 行，子任务 ID 和切片范围都不变。
func TestPostgres_CreateSegmentsIdempotent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := NewTestPostgres(t, ctx)
	taskID, segments := newSegmentBatch(t, ctx, store)

	first := insertAndRead(t, ctx, store, taskID, segments)
	retry := insertAndRead(t, ctx, store, taskID, segments)
	if !slices.Equal(first, retry) {
		t.Errorf("重复写入后子任务 ID 变化了，首次 %v，重试 %v", first, retry)
	}
}

// 10 个请求并发写入同一份清单，都应成功，最终只保留 5 行且顺序和时间范围正确。
func TestPostgres_CreateSegmentsConcurrent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := NewTestPostgres(t, ctx)
	taskID, segments := newSegmentBatch(t, ctx, store)

	insertConcurrently(t, ctx, store, taskID, segments)
	checkSegments(t, ctx, store, taskID, segments)
}

func insertAndRead(t *testing.T, ctx context.Context, store *Postgres, taskID uuid.UUID, segments []model.Segment) []uuid.UUID {
	t.Helper()
	if err := store.CreateSegments(ctx, taskID, slices.Clone(segments)); err != nil {
		t.Fatalf("批量创建子任务失败: %v", err)
	}
	return checkSegments(t, ctx, store, taskID, segments)
}

func insertConcurrently(t *testing.T, ctx context.Context, store *Postgres, taskID uuid.UUID, segments []model.Segment) {
	t.Helper()
	const requests = 10
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	ready.Add(requests)
	errs := make([]error, requests)
	for i := range requests {
		done.Go(func() {
			batch := slices.Clone(segments)
			ready.Done()
			<-start
			errs[i] = store.CreateSegments(ctx, taskID, batch)
		})
	}
	ready.Wait()
	close(start)
	done.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("第 %d 个请求失败: %v", i+1, err)
		}
	}
}

func newSegmentBatch(t *testing.T, ctx context.Context, store *Postgres) (uuid.UUID, []model.Segment) {
	t.Helper()
	parent := &model.Task{
		TaskID: uuid.New(), UserID: uuid.New(), InputFileID: uuid.New(), OutputFileID: uuid.New(),
		Type: "transcribe", Stage: "transcode", Status: model.StatusProcessing,
	}
	if err := store.Create(ctx, parent); err != nil {
		t.Fatal(err)
	}

	segments := []model.Segment{
		{Index: 0, StartMS: 0, EndMS: 117600},
		{Index: 1, StartMS: 117600, EndMS: 243000},
		{Index: 2, StartMS: 243000, EndMS: 358000},
		{Index: 3, StartMS: 358000, EndMS: 481000},
		{Index: 4, StartMS: 481000, EndMS: 600000},
	}
	return parent.TaskID, segments
}

// 核对数据库里的切片数量、编号和时间范围，按编号返回子任务 ID。
func checkSegments(t *testing.T, ctx context.Context, store *Postgres, taskID uuid.UUID, segments []model.Segment) []uuid.UUID {
	t.Helper()
	rows, err := store.conn.Query(ctx, `SELECT id, segment_index, start_ms, end_ms
	FROM task_segments WHERE task_id = $1 ORDER BY segment_index`, taskID)
	if err != nil {
		t.Fatal(err)
	}
	type segmentRow struct {
		ID             uuid.UUID
		Index          int
		StartMS, EndMS int64
	}
	stored, err := pgx.CollectRows(rows, pgx.RowToStructByPos[segmentRow])
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != len(segments) {
		t.Fatalf("得到 %d 条子任务，期望 5 条", len(stored))
	}
	ids := make([]uuid.UUID, len(stored))
	for i, got := range stored {
		want := segments[i]
		if got.Index != want.Index || got.StartMS != want.StartMS || got.EndMS != want.EndMS {
			t.Errorf("第 %d 个切片为 %+v，期望 %+v", i+1, got, want)
		}
		ids[i] = got.ID
	}
	return ids
}
