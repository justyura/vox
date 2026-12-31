package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	taskpb "github.com/justyura/vox/03_taskService/proto"
	"github.com/justyura/vox/04_transcriberService/internal/reporter"
	"github.com/justyura/vox/04_transcriberService/internal/transcript"
	"google.golang.org/grpc"
)

// 两份 JSON 都识别出了第 119 秒的 Yes.。只有整份转写稿上传成功后，才能上报父任务完成。
func TestMergeWorker_Handle(t *testing.T) {
	job := &mergeJob{}
	worker := NewMergeWorker(reporter.New(job, "merge"))
	if err := worker.Handle(t.Context(), job.message(t)); err != nil {
		t.Fatal(err)
	}
	job.checkSteps(t, "processing", "PUT", "completed")

	var got transcript.Result
	if err := json.Unmarshal(job.uploaded, &got); err != nil {
		t.Fatalf("最终文件不是有效的 JSON: %v", err)
	}
	want := []transcript.Segment{
		{StartMS: 116_000, EndMS: 117_000, Text: "Ready?"},
		{StartMS: 119_000, EndMS: 120_000, Text: "Yes."},
		{StartMS: 125_000, EndMS: 126_000, Text: "Next."},
	}
	if got.Text != "Ready? Yes. Next." || !slices.Equal(got.Segments, want) {
		t.Errorf("最终文件应按原录音顺序合并、校时并去重，实际 %+v", got)
	}
}

func TestMergeWorker_Fails(t *testing.T) {
	for _, tc := range []struct {
		name string
		job  *mergeJob
	}{
		{"第二片下载失败", &mergeJob{missingFile: true}},
		{"第二片的 JSON 损坏", &mergeJob{secondBody: `{"text":`}},
		{"第二片是错误信息而非转写稿", &mergeJob{secondBody: `{"error":"no transcript"}`}},
		{"切片编号重复", &mergeJob{duplicateIndex: true}},
		{"最终文件上传失败", &mergeJob{uploadFails: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := tc.job
			worker := NewMergeWorker(reporter.New(job, "merge"))
			if err := worker.Handle(t.Context(), job.message(t)); err == nil {
				t.Fatal("合并失败时 Handle 应返回错误")
			}
			if job.uploadFails {
				job.checkSteps(t, "processing", "PUT", "failed")
			} else {
				job.checkSteps(t, "processing", "failed") // 不能上传残缺的转写稿。
			}
		})
	}
}

// 静音片有合法的转写结果，只是没有识别到文字。
func TestMergeWorker_SilentSegment(t *testing.T) {
	job := &mergeJob{secondBody: `{"text":"","segments":null}`}
	worker := NewMergeWorker(reporter.New(job, "merge"))
	if err := worker.Handle(t.Context(), job.message(t)); err != nil {
		t.Fatal(err)
	}
	job.checkSteps(t, "processing", "PUT", "completed")
	var got transcript.Result
	if err := json.Unmarshal(job.uploaded, &got); err != nil {
		t.Fatal(err)
	}
	if got.Text != "Ready? Yes." || len(got.Segments) != 2 {
		t.Errorf("第二片静音时应保留第一片的转写结果，实际 %+v", got)
	}
}

// 用同一份记录核对 03 收到的上报和对象存储收到的 PUT 的先后顺序。
type mergeJob struct {
	taskpb.TaskManagerClient
	t              *testing.T
	parentID       string
	missingFile    bool
	secondBody     string
	duplicateIndex bool
	uploadFails    bool

	mu       sync.Mutex
	steps    []string
	uploaded []byte
}

// 模拟从队列解出的消息，故意把两片倒序排列。下载和上传都必须保留签名参数。
func (j *mergeJob) message(t *testing.T) MergeMessage {
	t.Helper()
	j.t = t
	j.parentID = uuid.NewString()
	srv := httptest.NewServer(j)
	t.Cleanup(srv.Close)
	secondIndex := 1
	if j.duplicateIndex {
		secondIndex = 0
	}
	body := fmt.Sprintf(`{
		"job_id": "%s",
		"segments": [
			{"index":%d,"start_ms":118000,"end_ms":240000,"result_url":"%s/second.json?sig=b"},
			{"index":0,"start_ms":0,"end_ms":122000,"result_url":"%s/first.json?sig=a"}
		],
		"output_url": "%s/final.json?sig=out"
	}`, j.parentID, secondIndex, srv.URL, srv.URL, srv.URL)
	var msg MergeMessage
	if err := json.Unmarshal([]byte(body), &msg); err != nil {
		t.Fatal(err)
	}
	return msg
}

func (j *mergeJob) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		j.checkSteps(j.t, "processing")
	}
	switch r.Method + " " + r.RequestURI {
	case "GET /first.json?sig=a":
		io.WriteString(w, `{"text":"Ready? Yes.","segments":[
			{"start_ms":116000,"end_ms":117000,"text":"Ready?"},
			{"start_ms":119000,"end_ms":120000,"text":"Yes."}]}`)
	case "GET /second.json?sig=b":
		if j.missingFile {
			// 错误响应也是合法 JSON，必须检查 HTTP 状态码。
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":"not found"}`)
			return
		}
		if j.secondBody != "" {
			io.WriteString(w, j.secondBody)
			return
		}
		io.WriteString(w, `{"text":"Yes. Next.","segments":[
			{"start_ms":1120,"end_ms":1920,"text":"Yes."},
			{"start_ms":7000,"end_ms":8000,"text":"Next."}]}`)
	case "PUT /final.json?sig=out":
		body, err := io.ReadAll(r.Body)
		j.mu.Lock()
		j.steps = append(j.steps, "PUT")
		j.uploaded = body
		j.mu.Unlock()
		if j.uploadFails || err != nil {
			w.WriteHeader(http.StatusInternalServerError)
		}
	default:
		j.t.Errorf("意外的存储请求 %s %s", r.Method, r.RequestURI)
		http.NotFound(w, r)
	}
}

func (j *mergeJob) UpdateStatus(_ context.Context, req *taskpb.UpdateStatusRequest, _ ...grpc.CallOption) (*taskpb.UpdateStatusResponse, error) {
	if req.TaskId != j.parentID || req.Stage != "merge" {
		j.t.Errorf("应上报父任务 %s 的 merge 阶段，实际为 %s/%s", j.parentID, req.TaskId, req.Stage)
	}
	j.mu.Lock()
	j.steps = append(j.steps, req.Status)
	j.mu.Unlock()
	return &taskpb.UpdateStatusResponse{}, nil
}

func (j *mergeJob) checkSteps(t *testing.T, want ...string) {
	t.Helper()
	j.mu.Lock()
	defer j.mu.Unlock()
	if !slices.Equal(j.steps, want) {
		t.Errorf("父任务上报与上传顺序为 %v，期望 %v", j.steps, want)
	}
}
