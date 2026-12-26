//go:build integration

package blob

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/joho/godotenv"
	"github.com/justyura/vox/02_fileService/internal/model"
)

// Feature: R2 集成测试 — 连真的 Cloudflare R2
// 需要网络和 02_fileService/cmd/.env 里的 R2_ 配置，平时不跑，要跑用：
// go test -tags=integration -run TestR2_Real -v ./02_fileService/internal/blob

// Scenario: 一个文件从上传到删除，真的 R2 每一步都认
func TestR2_Real(t *testing.T) {
	// Given: 连上真的 R2，准备一个不会重名的测试文件
	r2 := newRealR2(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fileID := fmt.Sprintf("integration-test-%d", time.Now().UnixNano())
	content := "hello r2"
	// 中途失败也要删掉测试文件
	t.Cleanup(func() { _ = r2.Delete(context.Background(), fileID) })

	// When: 用上传链接传文件
	link, err := r2.Upload(ctx, fileID)
	if err != nil {
		t.Fatalf("Upload 出错: %v", err)
	}
	send(t, ctx, http.MethodPut, link, content)

	// Then: 大小和传的一样
	size, err := r2.Stat(ctx, fileID)
	if err != nil {
		t.Fatalf("Stat 出错: %v", err)
	}
	if size != int64(len(content)) {
		t.Errorf("大小 = %d, 想要 %d", size, len(content))
	}

	// Then: 用下载链接拿回来，内容和传的一样
	link, err = r2.Download(ctx, fileID)
	if err != nil {
		t.Fatalf("Download 出错: %v", err)
	}
	if got := send(t, ctx, http.MethodGet, link, ""); got != content {
		t.Errorf("内容 = %q, 想要 %q", got, content)
	}

	// When: 删掉文件
	if err := r2.Delete(ctx, fileID); err != nil {
		t.Fatalf("Delete 出错: %v", err)
	}

	// Then: 再查就是找不到
	if _, err := r2.Stat(ctx, fileID); !errors.Is(err, model.ErrNotFound) {
		t.Errorf("删除后 Stat 的错误 = %v, 想要 ErrNotFound", err)
	}
}

// ---- 工具函数 ----

// newRealR2 用 cmd/.env 里的配置连真的 R2
func newRealR2(t *testing.T) *R2Client {
	t.Helper()
	_ = godotenv.Load("../../cmd/.env")
	r2, err := NewR2Client(
		os.Getenv("R2_ENDPOINT"),
		os.Getenv("R2_ACCESS_KEY_ID"),
		os.Getenv("R2_SECRET_ACCESS_KEY"),
		os.Getenv("R2_BUCKET"),
		time.Minute,
	)
	if err != nil {
		t.Fatalf("NewR2Client 出错: %v", err)
	}
	return r2
}

// send 像浏览器一样直接请求链接，返回响应内容
func send(t *testing.T, ctx context.Context, method, link, body string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, link, strings.NewReader(body))
	if err != nil {
		t.Fatalf("创建请求出错: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s 出错: %v", method, err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读响应出错: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s 状态码 = %d, 响应: %s", method, resp.StatusCode, got)
	}
	return string(got)
}
