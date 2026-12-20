package worker

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/justyura/vox/04_transcriberService/internal/transcript"
)

// Feature: 转写 worker — 领一条转写任务，下载音频 → 转写 → 上传 JSON → 上报

// Scenario: 一条正常的转写消息，从头处理到完成
func TestHandle(t *testing.T) {
	// Given: 一条转写消息（语言 en）；存储、转写器、上报都是假的
	storage := &fakeStorage{}
	srv := httptest.NewServer(storage)
	defer srv.Close()

	ts := &fakeTranscriber{result: transcript.Result{
		Text:     "Hello world.",
		Segments: []transcript.Segment{{StartMS: 0, EndMS: 1500, Text: "Hello world."}},
	}}
	rp := &fakeReporter{}
	msg := TaskMessage{
		JobID:     uuid.New(),
		InputURL:  srv.URL + "/audio",
		OutputURL: srv.URL + "/result",
		Language:  "en",
	}

	// When: worker 处理这条消息
	if err := NewWorker(ts, rp).Handle(context.Background(), msg); err != nil {
		t.Fatalf("Handle 出错: %v", err)
	}

	// Then: 依次上报 processing、completed；转写器收到 en；上传的是转写结果的 JSON
	if !sameList(rp.statuses, []string{"processing", "completed"}) {
		t.Errorf("上报 %v, 想要 [processing completed]", rp.statuses)
	}
	if ts.gotLang != "en" {
		t.Errorf("转写器收到语言 %q, 想要 en", ts.gotLang)
	}
	got := string(storage.uploaded)
	want := `{"text":"Hello world.","segments":[{"start_ms":0,"end_ms":1500,"text":"Hello world."}]}`
	if got != want {
		t.Errorf("上传内容\n得到 %s\n想要 %s", got, want)
	}
}

// 工具函数

// fakeTranscriber：不加载模型，直接返回设定好的结果，并记下收到的语言
type fakeTranscriber struct {
	result  transcript.Result
	gotLang string
}

func (f *fakeTranscriber) Transcribe(ctx context.Context, wavePath string, language string) (transcript.Result, error) {
	f.gotLang = language
	return f.result, nil
}

// fakeReporter：不发 gRPC，只把上报的状态按顺序记下来
type fakeReporter struct {
	statuses []string
}

func (f *fakeReporter) Report(ctx context.Context, jobID uuid.UUID, status string) error {
	f.statuses = append(f.statuses, status)
	return nil
}

// fakeStorage：代替 OSS。GET 返回一段假音频，PUT 把收到的内容记下来
type fakeStorage struct {
	uploaded []byte
}

func (s *fakeStorage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.Write([]byte("fake audio"))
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
