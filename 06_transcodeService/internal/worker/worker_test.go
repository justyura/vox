package worker

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
)

// Feature: 转码 worker — 领一条转码任务，下载原文件 → 转码 → 上传 → 上报

// Scenario: 一条正常的转码消息，从头处理到完成
func TestHandle(t *testing.T) {
	// Given: 一条转码消息；存储、转码器、上报都是假的
	storage := newFakeStorage(t, []byte("original audio"), "")
	nm := &fakeNormalizer{dir: t.TempDir()}
	rp := &fakeReporter{}
	msg := storage.message(0)

	// When: worker 处理这条消息
	if err := NewWorker(nm, rp).Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle 出错: %v", err)
	}

	// Then: 依次上报 processing、completed；转码器拿到的是下载下来的原文件；上传的是转码后的文件
	if !slices.Equal(rp.statuses, []string{"processing", "completed"}) {
		t.Errorf("上报 %v, 想要 [processing completed]", rp.statuses)
	}
	if nm.gotContent != "original audio" {
		t.Errorf("转码器拿到的文件内容是 %q, 想要下载下来的 \"original audio\"", nm.gotContent)
	}
	if got := storage.uploads()["/whole.wav"]; !slices.Equal(got, []string{"normalized wav"}) {
		t.Errorf("上传内容是 %q, 想要转码后的 \"normalized wav\"", got)
	}
}

// Scenario: 处理完后，硬盘上不留临时文件
func TestHandle_CleansTempFiles(t *testing.T) {
	// Given: 临时文件都放在一个空文件夹里
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	storage := newFakeStorage(t, []byte("original audio"), "")
	msg := storage.message(0)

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
	storage := newFakeStorage(t, []byte("original audio"), "/whole.wav")
	rp := &fakeReporter{}
	msg := storage.message(0)

	// When: worker 处理一条消息
	err := NewWorker(&fakeNormalizer{dir: dir}, rp).Handle(context.Background(), msg)

	// Then: 返回错误，上报 failed，文件夹还是空的
	if err == nil {
		t.Errorf("Handle: 没有报错, 想要上传失败的错误")
	}
	if !slices.Equal(rp.statuses, []string{"processing", "failed"}) {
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

// 模拟 OSS，保留签名参数和同一路径的每次上传记录。
type fakeStorage struct {
	URL    string
	mu     sync.Mutex
	bodies map[string][]string
}

func newFakeStorage(t *testing.T, audio []byte, failPath string) *fakeStorage {
	t.Helper()
	storage := &fakeStorage{bodies: make(map[string][]string)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/original" {
			w.Write(audio)
			return
		}
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// 小样本要比较完整内容，真实 WAV 只需检查前 44 字节。
		body, err := io.ReadAll(io.LimitReader(r.Body, 44))
		if err == nil {
			_, err = io.Copy(io.Discard, r.Body)
		}
		if err != nil {
			t.Errorf("读取上传内容失败: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		key := r.URL.RequestURI()
		storage.mu.Lock()
		storage.bodies[key] = append(storage.bodies[key], string(body))
		storage.mu.Unlock()
		if r.URL.Path == failPath {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)
	storage.URL = srv.URL
	return storage
}

func (s *fakeStorage) message(seconds int32) TaskMessage {
	return TaskMessage{
		JobID:          uuid.New(),
		InputURL:       s.URL + "/original",
		OutputURL:      s.URL + "/whole.wav",
		SegmentSeconds: seconds,
	}
}

func (s *fakeStorage) uploads() map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.bodies)
}
