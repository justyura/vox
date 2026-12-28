//go:build integration

package meta

import (
	"context"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/justyura/vox/03_taskService/internal/migrations"
	"github.com/justyura/vox/03_taskService/internal/model"
)

// 06 没收到第一次响应，重发同一批切片。03 应保留第一次创建的五个子任务。
func TestPostgres_CreateSegmentsIdempotent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := NewTestPostgres(t, ctx)
	taskID, segments := newSegmentBatch(t, ctx, store)

	createAndRead := func() []uuid.UUID {
		t.Helper()
		if err := store.CreateSegments(ctx, taskID, slices.Clone(segments)); err != nil {
			t.Fatalf("批量创建子任务失败: %v", err)
		}
		return checkSegments(t, ctx, store, taskID, segments)
	}

	first := createAndRead()
	retry := createAndRead()
	if !slices.Equal(first, retry) {
		t.Errorf("重复上报后子任务 ID 变化了，首次 %v，重试 %v", first, retry)
	}
}

// 让 10 个请求从空表开始竞争创建同一批子任务。
func TestPostgres_CreateSegmentsConcurrent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := NewTestPostgres(t, ctx)
	taskID, segments := newSegmentBatch(t, ctx, store)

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
	checkSegments(t, ctx, store, taskID, segments)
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

// 直接查库，核对 04 上报后每个子任务的状态和结果文件。
type StoredSegment struct {
	ID           uuid.UUID
	ResultFileID uuid.UUID
	Status       string
}

func ReadTestSegments(t *testing.T, ctx context.Context, store *Postgres, taskID uuid.UUID) []StoredSegment {
	t.Helper()
	rows, err := store.conn.Query(ctx, `
		SELECT id, result_file_id, status FROM task_segments
		WHERE task_id = $1 ORDER BY segment_index`, taskID)
	if err != nil {
		t.Fatal(err)
	}
	segments, err := pgx.CollectRows(rows, pgx.RowToStructByPos[StoredSegment])
	if err != nil {
		t.Fatal(err)
	}
	return segments
}

// 默认用临时 Docker 容器，也可以通过 TEST_DATABASE_URL 指定测试库。每次使用独立 schema。
func NewTestPostgres(t *testing.T, ctx context.Context) *Postgres {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		url = temporaryPostgres(t, ctx)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"test_" + uuid.NewString()}.Sanitize()
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := pool.Exec(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	if err := migrations.RunMigrations(db); err != nil {
		t.Fatal(err)
	}
	return &Postgres{conn: pool}
}
