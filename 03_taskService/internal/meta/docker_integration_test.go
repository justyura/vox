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
)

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
