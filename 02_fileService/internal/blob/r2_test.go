package blob

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/justyura/vox/02_fileService/internal/model"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Feature: R2 — 把文件存到 Cloudflare R2（这里不连真的 R2）

// Scenario: 上传和下载链接指向我们的 R2 账号、桶和文件，1 小时后过期
func TestR2_Links(t *testing.T) {
	// Given: 一个 R2 客户端，桶叫 vox-audio
	r2, err := NewR2Client("acc.r2.cloudflarestorage.com", "key", "secret", "vox-audio", time.Hour)
	if err != nil {
		t.Fatalf("NewR2Client 出错: %v", err)
	}

	// When: 申请上传和下载链接
	upload, err := r2.Upload(context.Background(), "file-1")
	if err != nil {
		t.Fatalf("Upload 出错: %v", err)
	}
	download, err := r2.Download(context.Background(), "file-1")
	if err != nil {
		t.Fatalf("Download 出错: %v", err)
	}

	// Then: 地址、有效期、区域都对，并且带签名
	for _, link := range []string{upload, download} {
		if !strings.HasPrefix(link, "https://acc.r2.cloudflarestorage.com/vox-audio/file-1?") {
			t.Errorf("链接地址不对: %s", link)
		}
		u, err := url.Parse(link)
		if err != nil {
			t.Fatalf("链接不是合法的 URL: %v", err)
		}
		q := u.Query()
		if q.Get("X-Amz-Expires") != "3600" {
			t.Errorf("有效期是 %s 秒, 想要 3600", q.Get("X-Amz-Expires"))
		}
		if !strings.Contains(q.Get("X-Amz-Credential"), "/auto/s3/") {
			t.Errorf("区域不是 auto: %s", q.Get("X-Amz-Credential"))
		}
		if q.Get("X-Amz-Signature") == "" {
			t.Errorf("链接没有签名: %s", link)
		}
	}
}

// Scenario: 少填一个配置，启动时就报错
func TestNewR2Client_MissingConfig(t *testing.T) {
	for _, c := range [][4]string{
		{"", "key", "secret", "bucket"},
		{"host", "", "secret", "bucket"},
		{"host", "key", "", "bucket"},
		{"host", "key", "secret", ""},
	} {
		if _, err := NewR2Client(c[0], c[1], c[2], c[3], time.Hour); err == nil {
			t.Errorf("配置 %q: 没有报错", c)
		}
	}
}

// Scenario: 文件在，返回它的大小
func TestR2_Stat(t *testing.T) {
	r2 := newFakeR2(t, 200)

	size, err := r2.Stat(context.Background(), "file-1")

	if err != nil || size != 1234 {
		t.Errorf("得到 %d, err %v, 想要 1234", size, err)
	}
}

// Scenario: 文件不在，返回 ErrNotFound，service 靠它判断"还没传完"
func TestR2_Stat_NotFound(t *testing.T) {
	r2 := newFakeR2(t, 404)

	_, err := r2.Stat(context.Background(), "file-1")

	if !errors.Is(err, model.ErrNotFound) {
		t.Errorf("得到 %v, 想要 ErrNotFound", err)
	}
}

// Scenario: 密钥没有权限，要报错，但不能说成文件不存在
func TestR2_Stat_Forbidden(t *testing.T) {
	r2 := newFakeR2(t, 403)

	_, err := r2.Stat(context.Background(), "file-1")

	if err == nil || errors.Is(err, model.ErrNotFound) {
		t.Errorf("得到 %v, 想要 ErrNotFound 以外的错误", err)
	}
}

// 工具函数

// newFakeR2 启动一个假的 R2，每个请求都返回 code；返回连着它的客户端
func newFakeR2(t *testing.T, code int) *R2Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code == 200 {
			w.Header().Set("Content-Length", "1234")
			w.Header().Set("Last-Modified", "Fri, 02 Jan 2026 03:04:05 GMT")
			w.Header().Set("ETag", `"abc"`)
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(srv.Close)

	// NewR2Client 只用 https，假的 R2 是 http，所以这里直接创建
	api, err := minio.New(strings.TrimPrefix(srv.URL, "http://"), &minio.Options{
		Creds:  credentials.NewStaticV4("key", "secret", ""),
		Region: "auto",
	})
	if err != nil {
		t.Fatalf("连接假 R2 出错: %v", err)
	}
	return &R2Client{api: api, bucket: "vox-audio", ttl: time.Hour}
}
