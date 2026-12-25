package blob

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Feature: MinIO — 桶名由配置决定，不能写死

// Scenario: 桶配成 my-bucket，上传、下载、查大小、删除用的都是它
func TestMinio_Bucket(t *testing.T) {
	// Given: 一个假的 MinIO，记下查大小和删除时访问的路径
	paths := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet: // 客户端第一次会先问桶在哪个区域
			w.Write([]byte(`<LocationConstraint></LocationConstraint>`))
		case http.MethodHead:
			paths["Stat"] = r.URL.Path
			w.Header().Set("Content-Length", "1234")
			w.Header().Set("Last-Modified", "Fri, 02 Jan 2026 03:04:05 GMT")
		case http.MethodDelete:
			paths["Delete"] = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	mc, err := NewMinioClient(strings.TrimPrefix(srv.URL, "http://"), "key", "secret", "my-bucket", time.Hour, false)
	if err != nil {
		t.Fatalf("NewMinioClient 出错: %v", err)
	}

	// When: 四个操作各做一次
	upload, err := mc.Upload(ctx, "file-1")
	if err != nil {
		t.Fatalf("Upload 出错: %v", err)
	}
	download, err := mc.Download(ctx, "file-1")
	if err != nil {
		t.Fatalf("Download 出错: %v", err)
	}
	if _, err := mc.Stat(ctx, "file-1"); err != nil {
		t.Fatalf("Stat 出错: %v", err)
	}
	if err := mc.Delete(ctx, "file-1"); err != nil {
		t.Fatalf("Delete 出错: %v", err)
	}

	// Then: 用的都是 my-bucket
	for name, link := range map[string]string{"Upload": upload, "Download": download} {
		if !strings.HasPrefix(link, srv.URL+"/my-bucket/file-1?") {
			t.Errorf("%s: 链接是 %s, 想要指向 my-bucket", name, link)
		}
	}
	for _, name := range []string{"Stat", "Delete"} {
		if paths[name] != "/my-bucket/file-1" {
			t.Errorf("%s: 访问了 %q, 想要 /my-bucket/file-1", name, paths[name])
		}
	}
}
