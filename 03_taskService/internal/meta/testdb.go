//go:build integration

package meta

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/justyura/vox/03_taskService/internal/migrations"
)

// 仅在 -tags=integration 下编译。这里需要访问私有连接池，所以由 meta 提供，
// 让数据库测试和 integration 包共用同一套临时库、迁移和清理逻辑。

// StoredSegment 是直接从数据库读取的子任务状态，不依赖 03 的业务查询。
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

func temporaryPostgres(t *testing.T, ctx context.Context) string {
	t.Helper()
	password := uuid.NewString()
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-d",
		"-p", "127.0.0.1::5432", "-e", "POSTGRES_PASSWORD", "postgres:16-alpine")
	cmd.Env = append(os.Environ(), "POSTGRES_PASSWORD="+password)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("临时 PostgreSQL 启动失败，请检查 Docker Desktop 或设置 TEST_DATABASE_URL: %v %s", err, stderr.String())
	}
	id := strings.TrimSpace(string(out))
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := exec.CommandContext(cleanup, "docker", "stop", id).Run(); err != nil {
			t.Errorf("停止临时 PostgreSQL %s 失败: %v", id, err)
		}
	})

	addr, err := exec.CommandContext(ctx, "docker", "port", id, "5432/tcp").Output()
	if err != nil {
		t.Fatalf("读取临时 PostgreSQL 端口失败: %v", err)
	}
	// 初始化阶段的临时实例只监听 Unix socket，等最终实例开始接受 TCP 连接。
	for {
		if exec.CommandContext(ctx, "docker", "exec", id, "pg_isready", "-h", "127.0.0.1", "-U", "postgres").Run() == nil {
			return "postgres://postgres:" + password + "@" + strings.TrimSpace(string(addr)) + "/postgres?sslmode=disable"
		}
		select {
		case <-ctx.Done():
			t.Fatalf("临时 PostgreSQL 未就绪: %v", ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
}
