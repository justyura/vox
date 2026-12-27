package worker

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

// Feature: 转码 worker — 领一条转码任务，下载原文件 → 转码 → 上传 → 上报

// Scenario: 一条正常的转码消息，从头处理到完成
func TestHandle(t *testing.T) {
	// Given: 一条转码消息；存储、转码器、上报都是假的
	storage := &fakeStorage{}
	srv := httptest.NewServer(storage)
	defer srv.Close()

	nm := &fakeNormalizer{dir: t.TempDir()}
	rp := &fakeReporter{}
	msg := TaskMessage{
		JobID:     uuid.New(),
		InputURL:  srv.URL + "/original",
		OutputURL: srv.URL + "/normalized",
	}

	// When: worker 处理这条消息
	if err := NewWorker(nm, rp).Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle 出错: %v", err)
	}

	// Then: 依次上报 processing、completed；转码器拿到的是下载下来的原文件；上传的是转码后的文件
	if !sameList(rp.statuses, []string{"processing", "completed"}) {
		t.Errorf("上报 %v, 想要 [processing completed]", rp.statuses)
	}
	if nm.gotContent != "original audio" {
		t.Errorf("转码器拿到的文件内容是 %q, 想要下载下来的 \"original audio\"", nm.gotContent)
	}
	if string(storage.uploaded) != "normalized wav" {
		t.Errorf("上传内容是 %q, 想要转码后的 \"normalized wav\"", storage.uploaded)
	}
}

// Scenario: 处理完后，硬盘上不留临时文件
func TestHandle_CleansTempFiles(t *testing.T) {
	// Given: 临时文件都放在一个空文件夹里
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	srv := httptest.NewServer(&fakeStorage{})
	defer srv.Close()
	msg := TaskMessage{JobID: uuid.New(), InputURL: srv.URL, OutputURL: srv.URL}

	// When: worker 处理一条消息
	if err := NewWorker(&fakeNormalizer{dir: dir}, &fakeReporter{}).Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle 出错: %v", err)
	}

	// Then: 文件夹还是空的
	if left := listDir(t, dir); len(left) != 0 {
		t.Errorf("留下了临时文件 %v", left)
	}
}

// Scenario: 上传失败，上报 failed，硬盘上也不留临时文件
func TestHandle_UploadFails(t *testing.T) {
	// Given: 存储能下载，但上传会失败
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	srv := httptest.NewServer(&fakeStorage{uploadFails: true})
	defer srv.Close()
	rp := &fakeReporter{}
	msg := TaskMessage{JobID: uuid.New(), InputURL: srv.URL, OutputURL: srv.URL}

	// When: worker 处理一条消息
	err := NewWorker(&fakeNormalizer{dir: dir}, rp).Handle(context.Background(), msg)

	// Then: 返回错误，上报 failed，文件夹还是空的
	if err == nil {
		t.Errorf("Handle: 没有报错, 想要上传失败的错误")
	}
	if !sameList(rp.statuses, []string{"processing", "failed"}) {
		t.Errorf("上报 %v, 想要 [processing failed]", rp.statuses)
	}
	if left := listDir(t, dir); len(left) != 0 {
		t.Errorf("留下了临时文件 %v", left)
	}
}

// 工具函数

// listDir 列出文件夹里的文件名
func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读文件夹出错: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// fakeNormalizer：不跑 ffmpeg。记下收到的文件内容，输出一个内容为 "normalized wav" 的文件
type fakeNormalizer struct {
	Normalizer
	dir        string
	gotContent string
}

func (f *fakeNormalizer) Normalize(ctx context.Context, src string) (string, error) {
	b, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	f.gotContent = string(b)
	dst := filepath.Join(f.dir, "normalized.wav")
	if err := os.WriteFile(dst, []byte("normalized wav"), 0o644); err != nil {
		return "", err
	}
	return dst, nil
}

// fakeReporter：不发 gRPC，只把上报的状态按顺序记下来
type fakeReporter struct {
	Reporter
	statuses []string
}

func (f *fakeReporter) Report(ctx context.Context, jobID uuid.UUID, status string) error {
	f.statuses = append(f.statuses, status)
	return nil
}

// fakeStorage：代替 OSS。GET 返回原文件，PUT 把收到的内容记下来。uploadFails 为 true 时 PUT 返回 500
type fakeStorage struct {
	uploaded    []byte
	uploadFails bool
}

func (s *fakeStorage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.Write([]byte("original audio"))
		return
	}
	if s.uploadFails {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	s.uploaded, _ = io.ReadAll(r.Body)
}

// sameList 判断两个字符串列表是否完全一样（顺序也要一样）
func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
