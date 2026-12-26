//go:build integration

package meta

import (
	"context"
	"database/sql"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/justyura/vox/01_apiService/internal/migrations"
	"github.com/justyura/vox/01_apiService/internal/model"
)

// Feature: 用户数据库集成测试 — 连真的 Postgres
// 平时不跑。要跑先起一个空的 Postgres，再把地址放进 TEST_DATABASE_URL：
// docker run --rm -d --name vox-test-db -e POSTGRES_PASSWORD=test -p 127.0.0.1:55432:5432 postgres:16-alpine
// TEST_DATABASE_URL='postgres://postgres:test@127.0.0.1:55432/postgres?sslmode=disable' go test -count=1 -tags=integration -v ./01_apiService/internal/meta
// docker stop vox-test-db

// Scenario: 50 个人同时登录，每个人都能查到自己的账号
func TestPostgres_ManyUsersAtOnce(t *testing.T) {
	// Given: 数据库里有一个用户
	store := newTestPostgres(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	user := &model.User{ID: uuid.New(), Email: uuid.NewString() + "@example.com", Password: "hash"}
	if err := store.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser 出错: %v", err)
	}

	// When: 50 个请求同时查这个用户
	const people = 50
	errs := make([]error, people)
	var wg sync.WaitGroup
	for i := range people {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = store.GetUserByEmail(ctx, user.Email)
		}()
	}
	wg.Wait()

	// Then: 一个都不能失败
	failed := 0
	var lastErr error
	for _, err := range errs {
		if err != nil {
			failed++
			lastErr = err
		}
	}
	if failed > 0 {
		t.Errorf("%d 个人里有 %d 个失败，例如: %v", people, failed, lastErr)
	}
}

// 工具函数

// newTestPostgres 连上测试数据库，建好表
func newTestPostgres(t *testing.T) *Postgres {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Fatal("先设置 TEST_DATABASE_URL")
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatalf("打开数据库出错: %v", err)
	}
	defer db.Close()
	if err := migrations.RunMigrations(db); err != nil {
		t.Fatalf("建表出错: %v", err)
	}
	store, err := NewPostgres(context.Background(), url)
	if err != nil {
		t.Fatalf("NewPostgres 出错: %v", err)
	}
	return store
}
